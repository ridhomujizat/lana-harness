package devices

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// PathLAN and PathTailscale identify the transport used for a peer request.
	PathLAN       = "lan"
	PathTailscale = "tailscale"

	// lanConnectTimeout bounds the LAN connect attempt in Auto mode (API §4a).
	lanConnectTimeout = 1 * time.Second
)

// Endpoint identifies a concrete URL base and transport for reaching a peer.
type Endpoint struct {
	Path      string // PathLAN or PathTailscale
	BaseURL   string // e.g. "https://192.168.1.12:18301" or "https://host.ts.net"
	Transport http.RoundTripper
}

// ErrNoPath reports that no allowed path is configured for a peer.
var ErrNoPath = errors.New("devices: no allowed path for peer")

// PathManager picks between LAN and Tailscale per peer, remembers the last
// path that worked, and builds certificate-pinned TLS transports for LAN.
type PathManager struct {
	store     *Store
	tsBase    http.RoundTripper
	mdnsFind  func(ctx context.Context, id string) ([]MDNSRecord, error)
	lanDialer func(pinSHA256 string, timeout time.Duration) *http.Transport

	mu       sync.Mutex
	lastGood map[string]Endpoint
}

// NewPathManager creates a PathManager. tsBase nil uses http.DefaultTransport.
func NewPathManager(store *Store, tsBase http.RoundTripper) *PathManager {
	if tsBase == nil {
		tsBase = http.DefaultTransport
	}
	pm := &PathManager{
		store:    store,
		tsBase:   tsBase,
		lastGood: map[string]Endpoint{},
	}
	pm.mdnsFind = func(ctx context.Context, id string) ([]MDNSRecord, error) {
		recs, err := BrowseMDNS(ctx, 1500*time.Millisecond, store.SelfID())
		if err != nil {
			return nil, err
		}
		var matched []MDNSRecord
		for _, r := range recs {
			if r.ID == id {
				matched = append(matched, r)
			}
		}
		return matched, nil
	}
	pm.lanDialer = defaultLANTransport
	return pm
}

// SetMDNSLookup overrides mDNS lookup (for unit tests).
func (pm *PathManager) SetMDNSLookup(fn func(ctx context.Context, id string) ([]MDNSRecord, error)) {
	pm.mu.Lock()
	pm.mdnsFind = fn
	pm.mu.Unlock()
}

// SetLANTransportFactory overrides LAN transport creation (for unit tests).
func (pm *PathManager) SetLANTransportFactory(fn func(pinSHA256 string, timeout time.Duration) *http.Transport) {
	pm.mu.Lock()
	pm.lanDialer = fn
	pm.mu.Unlock()
}

// Candidates returns the ordered endpoints allowed for peer according to its
// Connection setting, putting the last working endpoint first (spec 95 §4a).
func (pm *PathManager) Candidates(peer Peer) []Endpoint {
	mode := peer.Connection
	if mode == "" {
		mode = ConnectionAuto
	}
	timeout := 5 * time.Second
	if mode == ConnectionAuto {
		timeout = lanConnectTimeout
	}

	var lan []Endpoint
	if AllowsLAN(mode) && peer.LANPort > 0 && peer.CertSHA256 != "" {
		tr := pm.lanDialer(peer.CertSHA256, timeout)
		for _, ip := range peer.LANAddrs {
			lan = append(lan, Endpoint{
				Path:      PathLAN,
				BaseURL:   "https://" + FormatLANAddr(ip, peer.LANPort),
				Transport: tr,
			})
		}
	}

	var ts []Endpoint
	if AllowsTailscale(mode) && normalizeHost(peer.Host) != "" {
		ts = append(ts, Endpoint{
			Path:      PathTailscale,
			BaseURL:   "https://" + normalizeHost(peer.Host),
			Transport: pm.tsBase,
		})
	}

	// Order by mode: Auto tries LAN first, then Tailscale.
	ordered := make([]Endpoint, 0, len(lan)+len(ts))
	ordered = append(ordered, lan...)
	ordered = append(ordered, ts...)

	pm.mu.Lock()
	last, hasLast := pm.lastGood[peer.ID]
	pm.mu.Unlock()
	if hasLast {
		for i, ep := range ordered {
			if ep.Path == last.Path && ep.BaseURL == last.BaseURL {
				if i > 0 {
					copy(ordered[1:i+1], ordered[0:i])
					ordered[0] = ep
				}
				break
			}
		}
	}
	return ordered
}

// DiscoverLANFallback queries mDNS for peer.ID if LAN is allowed.
func (pm *PathManager) DiscoverLANFallback(ctx context.Context, peer Peer) []Endpoint {
	if !AllowsLAN(peer.Connection) || peer.CertSHA256 == "" {
		return nil
	}
	pm.mu.Lock()
	fn := pm.mdnsFind
	pm.mu.Unlock()
	if fn == nil {
		return nil
	}
	recs, err := fn(ctx, peer.ID)
	if err != nil || len(recs) == 0 {
		return nil
	}
	timeout := 5 * time.Second
	if peer.Connection == ConnectionAuto {
		timeout = lanConnectTimeout
	}
	tr := pm.lanDialer(peer.CertSHA256, timeout)
	var out []Endpoint
	for _, r := range recs {
		for _, ip := range r.Addrs {
			out = append(out, Endpoint{
				Path:      PathLAN,
				BaseURL:   "https://" + FormatLANAddr(ip, r.Port),
				Transport: tr,
			})
		}
	}
	return out
}

// Remember records ep as the last working endpoint for peerID.
// Returns true if the path switched from a previously known path.
func (pm *PathManager) Remember(peerID string, ep Endpoint) bool {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	prev, ok := pm.lastGood[peerID]
	pm.lastGood[peerID] = ep
	return ok && (prev.Path != ep.Path || prev.BaseURL != ep.BaseURL)
}

// ClearLast drops any cached working endpoint for peerID (e.g. on unlink or
// when connection mode changes).
func (pm *PathManager) ClearLast(peerID string) {
	pm.mu.Lock()
	delete(pm.lastGood, peerID)
	pm.mu.Unlock()
}

// LastEndpoint returns the last working endpoint for peerID, if known.
func (pm *PathManager) LastEndpoint(peerID string) (Endpoint, bool) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	ep, ok := pm.lastGood[peerID]
	return ep, ok
}

// BestEndpoint returns the preferred endpoint for proxying to peer.
func (pm *PathManager) BestEndpoint(peer Peer) (Endpoint, error) {
	cands := pm.Candidates(peer)
	if len(cands) == 0 {
		return Endpoint{}, ErrNoPath
	}
	return cands[0], nil
}

// PairingLANTransport returns a short-lived TLS 1.3 transport that skips CA
// verification for TOFU pairing over the home network (REQ-MDV-094).
// It is never used after pairing completes; post-pairing calls pin cert_sha256.
func PairingLANTransport(timeout time.Duration) *http.Transport {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout}
	return &http.Transport{
		DialContext: dialer.DialContext,
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS13,
			InsecureSkipVerify: true, //nolint:gosec // TOFU pairing only; pinned via cert_sha256 afterward (REQ-MDV-094)
		},
		ForceAttemptHTTP2: false,
	}
}

func defaultLANTransport(pinSHA256 string, timeout time.Duration) *http.Transport {
	want := strings.ToLower(strings.TrimSpace(pinSHA256))
	dialer := &net.Dialer{Timeout: timeout}
	return &http.Transport{
		DialContext: dialer.DialContext,
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS13,
			InsecureSkipVerify: true, //nolint:gosec // verified manually against pinned cert_sha256 below
			VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
				if len(rawCerts) == 0 {
					return errors.New("devices lan: peer presented no certificate")
				}
				sum := sha256.Sum256(rawCerts[0])
				got := hex.EncodeToString(sum[:])
				if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
					return fmt.Errorf("devices lan: peer certificate mismatch")
				}
				return nil
			},
		},
		ForceAttemptHTTP2: false,
	}
}
