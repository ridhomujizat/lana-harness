package devices

import (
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
)

// Endpoint identifies a concrete URL base and transport for reaching a peer.
type Endpoint struct {
	Path      string // PathLAN or PathTailscale
	BaseURL   string // e.g. "https://192.168.1.12:18301" or "https://host.ts.net"
	Transport http.RoundTripper
}

// ErrNoPath reports that no configured path is available for a peer.
var ErrNoPath = errors.New("devices: no configured path for peer")

// PathManager resolves the single configured transport (Tailscale or LAN) for
// a peer without auto-fallback or mDNS discovery, and builds certificate-pinned
// TLS 1.3 transports for LAN peers.
type PathManager struct {
	store     *Store
	tsBase    http.RoundTripper
	lanDialer func(pinSHA256 string, timeout time.Duration) *http.Transport

	mu       sync.Mutex
	lastGood map[string]Endpoint
	// lan keeps one transport per certificate. A new one for each request
	// would leave its idle connection open.
	lan map[string]*http.Transport
}

// NewPathManager creates a PathManager. tsBase nil uses http.DefaultTransport.
func NewPathManager(store *Store, tsBase http.RoundTripper) *PathManager {
	if tsBase == nil {
		tsBase = http.DefaultTransport
	}
	return &PathManager{
		store:     store,
		tsBase:    tsBase,
		lanDialer: defaultLANTransport,
		lastGood:  map[string]Endpoint{},
		lan:       map[string]*http.Transport{},
	}
}

// SetLANTransportFactory overrides LAN transport creation (for unit tests).
func (pm *PathManager) SetLANTransportFactory(fn func(pinSHA256 string, timeout time.Duration) *http.Transport) {
	pm.mu.Lock()
	pm.lanDialer = fn
	pm.lan = map[string]*http.Transport{}
	pm.mu.Unlock()
}

// Candidates returns endpoints strictly for the peer's configured Connection
// mode (tailscale or lan). It never falls back across transports.
func (pm *PathManager) Candidates(peer Peer) []Endpoint {
	mode := normalizePeerConnection(peer)
	const timeout = 5 * time.Second

	var ordered []Endpoint
	switch mode {
	case ConnectionLAN:
		if peer.LANPort > 0 && peer.CertSHA256 != "" {
			tr := pm.lanTransport(peer.CertSHA256, timeout)
			for _, ip := range peer.LANAddrs {
				ordered = append(ordered, Endpoint{
					Path:      PathLAN,
					BaseURL:   "https://" + FormatLANAddr(ip, peer.LANPort),
					Transport: tr,
				})
			}
		}
	case ConnectionTailscale:
		if host := normalizeHost(peer.Host); host != "" {
			ordered = append(ordered, Endpoint{
				Path:      PathTailscale,
				BaseURL:   "https://" + host,
				Transport: pm.tsBase,
			})
		}
	}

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

func (pm *PathManager) lanTransport(pin string, timeout time.Duration) *http.Transport {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	tr := pm.lan[pin]
	if tr == nil {
		tr = pm.lanDialer(pin, timeout)
		pm.lan[pin] = tr
	}
	return tr
}

// Remember records ep as the last working endpoint for peerID.
// Returns true if the endpoint changed.
func (pm *PathManager) Remember(peerID string, ep Endpoint) bool {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	prev, ok := pm.lastGood[peerID]
	pm.lastGood[peerID] = ep
	return ok && (prev.Path != ep.Path || prev.BaseURL != ep.BaseURL)
}

// ClearLast drops any cached working endpoint for peerID (e.g. on disconnect,
// unlink, or address update).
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

// PairingLANTransport returns a short-lived TLS 1.3 transport used strictly for
// the initial HelloLAN probe during manual LAN pairing; the caller captures the
// presented certificate SHA-256 and pins it for all subsequent calls.
func PairingLANTransport(timeout time.Duration) *http.Transport {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	dialer := &net.Dialer{Timeout: timeout}
	return &http.Transport{
		DialContext: dialer.DialContext,
		TLSClientConfig: &tls.Config{
			MinVersion:         tls.VersionTLS13,
			InsecureSkipVerify: true, //nolint:gosec // initial HelloLAN probe only; fingerprint verified & pinned immediately
		},
		ForceAttemptHTTP2: false,
	}
}

// PinnedLANTransport returns a TLS 1.3 transport pinned to pinSHA256.
func PinnedLANTransport(pinSHA256 string, timeout time.Duration) *http.Transport {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return defaultLANTransport(pinSHA256, timeout)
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
		IdleConnTimeout:   90 * time.Second,
	}
}
