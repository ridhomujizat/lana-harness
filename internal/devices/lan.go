package devices

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	lanCertFile = "devices-cert.pem"
	lanKeyFile  = "devices-key.pem"
	// LANPairingDuration is how long explicit "Allow LAN pairing" stays open.
	LANPairingDuration = 5 * time.Minute
	// LANInboundLease keeps the LAN listener open while a paired remote peer is
	// actively connected and polling (cleared immediately on /v1/peer/disconnect).
	LANInboundLease = 45 * time.Second
	// LANWorkLease keeps it open longer after a call about a task step, so a peer
	// that lost its connection can still fetch the result.
	LANWorkLease = time.Hour
)

// LANCert holds this laptop's self-signed TLS 1.3 certificate and its SHA-256
// hex fingerprint.
type LANCert struct {
	Cert        tls.Certificate
	Fingerprint string
}

// LoadOrCreateLANCert loads <home>/devices-cert.pem and devices-key.pem, or
// creates an ECDSA P-256 self-signed certificate valid for 10 years (mode 0600).
func LoadOrCreateLANCert(home, selfID string) (*LANCert, error) {
	certPath := filepath.Join(home, lanCertFile)
	keyPath := filepath.Join(home, lanKeyFile)
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err == nil && len(cert.Certificate) > 0 {
		sum := sha256.Sum256(cert.Certificate[0])
		return &LANCert{Cert: cert, Fingerprint: hex.EncodeToString(sum[:])}, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("devices cert: load: %w", err)
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return nil, fmt.Errorf("devices cert: mkdir: %w", err)
	}
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("devices cert: keygen: %w", err)
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return nil, fmt.Errorf("devices cert: serial: %w", err)
	}
	now := time.Now().UTC()
	tmpl := x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName: "lana-" + selfID,
		},
		NotBefore:             now.Add(-5 * time.Minute),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return nil, fmt.Errorf("devices cert: create: %w", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return nil, fmt.Errorf("devices cert: marshal key: %w", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	if err := writeFileAtomic(certPath, certPEM, 0o600); err != nil {
		return nil, fmt.Errorf("devices cert: write cert: %w", err)
	}
	if err := writeFileAtomic(keyPath, keyPEM, 0o600); err != nil {
		return nil, fmt.Errorf("devices cert: write key: %w", err)
	}
	loaded, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(der)
	return &LANCert{Cert: loaded, Fingerprint: hex.EncodeToString(sum[:])}, nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".lana-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// LocalLANAddrs returns this machine's non-loopback private/LAN IPv4 addresses.
func LocalLANAddrs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		// Skip Tailscale utun/tailscale0 interfaces (100.64.0.0/10).
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			if isCGNAT(ip) {
				continue
			}
			out = append(out, ip.String())
		}
	}
	return dedupStrings(out)
}

func isCGNAT(ip net.IP) bool {
	ip4 := ip.To4()
	if ip4 == nil {
		return false
	}
	return ip4[0] == 100 && ip4[1] >= 64 && ip4[1] <= 127
}

// FormatLANAddr joins ip and port for dialing.
func FormatLANAddr(ip string, port int) string {
	return net.JoinHostPort(ip, strconv.Itoa(port))
}

// ParseLANAddr validates a "host:port" address.
func ParseLANAddr(addr string) (string, int, error) {
	h, p, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		return "", 0, fmt.Errorf("invalid lan address %q: %w", addr, err)
	}
	port, err := strconv.Atoi(p)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("invalid lan port %q", p)
	}
	return h, port, nil
}

// NormalizeLANAddr parses "host:port" or bare host/IP (filling defaultPort).
func NormalizeLANAddr(addr string, defaultPort int) (string, int, error) {
	raw := strings.TrimSpace(addr)
	raw = strings.TrimPrefix(strings.TrimPrefix(raw, "https://"), "http://")
	raw = strings.TrimSuffix(raw, "/")
	if raw == "" {
		return "", 0, errors.New("LAN address is required")
	}
	if _, _, err := net.SplitHostPort(raw); err == nil {
		return ParseLANAddr(raw)
	}
	if defaultPort <= 0 {
		defaultPort = 18301
	}
	host := strings.Trim(raw, "[]")
	if host == "" {
		return "", 0, fmt.Errorf("invalid lan address %q", addr)
	}
	return host, defaultPort, nil
}

// LANServer manages the TLS 1.3 LAN peer listener strictly via explicit user
// actions (no mDNS broadcast, closed by default at startup).
//
// The listener stays open ONLY when:
//   - the user explicitly enabled "Allow LAN pairing" (5-minute window), OR
//   - at least one LAN peer is actively connected (outbound or inbound lease), OR
//   - shared memory syncs with a LAN peer (spec 97). Alone, this opens only the
//     memory routes: see PeerRoutesOpen.
//
// As soon as none of these holds, the listener closes automatically.
type LANServer struct {
	store     *Store
	cert      *LANCert
	port      int
	version   string
	handler   http.Handler
	bus       *Bus
	hasActive func() bool
	hasMemory func() bool
	now       func() time.Time

	mu           sync.Mutex
	server       *http.Server
	listeners    []net.Listener
	pairingUntil time.Time
	inboundUntil map[string]time.Time
	timer        *time.Timer
	closed       bool
}

// NewLANServer creates a LAN peer listener controller (closed by default).
func NewLANServer(store *Store, cert *LANCert, port int, version string, handler http.Handler) *LANServer {
	if port <= 0 {
		port = 18301
	}
	return &LANServer{
		store:        store,
		cert:         cert,
		port:         port,
		version:      version,
		handler:      handler,
		now:          time.Now,
		inboundUntil: map[string]time.Time{},
	}
}

// SetBus attaches an event bus to publish LAN pairing window state changes.
func (l *LANServer) SetBus(bus *Bus) {
	l.mu.Lock()
	l.bus = bus
	l.mu.Unlock()
}

// SetHasActiveLAN registers the callback reporting whether any LAN peer is
// currently connected outbound.
func (l *LANServer) SetHasActiveLAN(fn func() bool) {
	l.mu.Lock()
	l.hasActive = fn
	l.mu.Unlock()
}

// SetHasMemorySync registers the callback reporting whether shared memory syncs
// with any LAN peer.
func (l *LANServer) SetHasMemorySync(fn func() bool) {
	l.mu.Lock()
	l.hasMemory = fn
	l.mu.Unlock()
}

// PeerRoutesOpen reports whether a linked laptop may use more than the shared
// memory routes: the owner connected a LAN laptop or opened the pairing window.
func (l *LANServer) PeerRoutesOpen() bool {
	l.mu.Lock()
	now := l.now()
	open := now.Before(l.pairingUntil)
	for _, until := range l.inboundUntil {
		open = open || now.Before(until)
	}
	hasActive := l.hasActive
	l.mu.Unlock()
	return open || hasActive != nil && hasActive()
}

// SetClock overrides time.Now for unit tests.
func (l *LANServer) SetClock(fn func() time.Time) {
	l.mu.Lock()
	l.now = fn
	l.mu.Unlock()
}

// Port returns the configured TCP port.
func (l *LANServer) Port() int { return l.port }

// IsOpen reports whether the listener is currently accepting connections.
func (l *LANServer) IsOpen() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.server != nil
}

// PairingAllowed reports whether incoming LAN pairing is currently enabled.
func (l *LANServer) PairingAllowed() bool {
	active, _ := l.PairingStatus()
	return active
}

// PairingStatus reports whether the explicit LAN pairing window is active and
// when it expires.
func (l *LANServer) PairingStatus() (bool, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.pairingUntil.IsZero() && l.now().Before(l.pairingUntil) {
		return true, l.pairingUntil
	}
	return false, time.Time{}
}

// AllowPairing explicitly opens the LAN listener and enables incoming LAN
// pairing for d (default LANPairingDuration = 5 minutes).
func (l *LANServer) AllowPairing(d time.Duration) (time.Time, error) {
	if d <= 0 {
		d = LANPairingDuration
	}
	l.mu.Lock()
	until := l.now().UTC().Add(d)
	l.pairingUntil = until
	l.scheduleReconcileLocked()
	l.mu.Unlock()

	if err := l.Reconcile(); err != nil {
		l.mu.Lock()
		l.pairingUntil = time.Time{}
		l.mu.Unlock()
		return time.Time{}, err
	}
	l.publishPairingState(true, until)
	return until, nil
}

// DisablePairing closes the explicit LAN pairing window immediately and closes
// the listener if no active LAN peer connections remain.
func (l *LANServer) DisablePairing() {
	l.mu.Lock()
	wasActive := !l.pairingUntil.IsZero() && l.now().Before(l.pairingUntil)
	l.pairingUntil = time.Time{}
	l.mu.Unlock()

	_ = l.Reconcile()
	if wasActive {
		l.publishPairingState(false, time.Time{})
	}
}

// TouchInbound extends an authenticated paired peer's inbound LAN lease so the
// listener stays open while that peer remains connected.
func (l *LANServer) TouchInbound(peerID string) { l.extendInbound(peerID, LANInboundLease) }

// HoldInbound does the same for LANWorkLease.
func (l *LANServer) HoldInbound(peerID string) { l.extendInbound(peerID, LANWorkLease) }

func (l *LANServer) extendInbound(peerID string, lease time.Duration) {
	if peerID == "" {
		return
	}
	l.mu.Lock()
	if until := l.now().UTC().Add(lease); until.After(l.inboundUntil[peerID]) {
		l.inboundUntil[peerID] = until
	}
	l.scheduleReconcileLocked()
	l.mu.Unlock()
}

// DropInbound removes an inbound LAN lease immediately (e.g. on peer disconnect
// or unlink) and closes the listener if nothing else needs it.
func (l *LANServer) DropInbound(peerID string) {
	if peerID == "" {
		return
	}
	l.mu.Lock()
	delete(l.inboundUntil, peerID)
	l.mu.Unlock()
	_ = l.Reconcile()
}

// Reconcile opens or closes the listener based strictly on active LAN
// connections and the explicit pairing window.
func (l *LANServer) Reconcile() error {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	now := l.now()
	pairingWasSet := !l.pairingUntil.IsZero()
	pairingActive := pairingWasSet && now.Before(l.pairingUntil)
	pairingExpired := pairingWasSet && !pairingActive
	if pairingExpired {
		l.pairingUntil = time.Time{}
	}
	for id, exp := range l.inboundUntil {
		if !now.Before(exp) {
			delete(l.inboundUntil, id)
		}
	}
	hasInbound := len(l.inboundUntil) > 0
	hasActiveFn, hasMemoryFn := l.hasActive, l.hasMemory
	l.mu.Unlock()

	hasOutbound := hasActiveFn != nil && hasActiveFn()
	want := pairingActive || hasInbound || hasOutbound || hasMemoryFn != nil && hasMemoryFn()

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return nil
	}
	var err error
	if want && l.server == nil {
		err = l.openLocked()
	} else if !want && l.server != nil {
		l.closeLocked()
	}
	l.scheduleReconcileLocked()
	l.mu.Unlock()

	if pairingExpired {
		l.publishPairingState(false, time.Time{})
	}
	return err
}

func (l *LANServer) scheduleReconcileLocked() {
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	if l.closed {
		return
	}
	now := l.now()
	var earliest time.Time
	if !l.pairingUntil.IsZero() && now.Before(l.pairingUntil) {
		earliest = l.pairingUntil
	}
	for _, exp := range l.inboundUntil {
		if now.Before(exp) && (earliest.IsZero() || exp.Before(earliest)) {
			earliest = exp
		}
	}
	if earliest.IsZero() {
		return
	}
	wait := earliest.Sub(now) + 50*time.Millisecond
	if wait < 50*time.Millisecond {
		wait = 50 * time.Millisecond
	}
	l.timer = time.AfterFunc(wait, func() {
		_ = l.Reconcile()
	})
}

func (l *LANServer) publishPairingState(active bool, expiresAt time.Time) {
	l.mu.Lock()
	bus := l.bus
	l.mu.Unlock()
	if bus == nil {
		return
	}
	payload := map[string]any{"active": active}
	if active && !expiresAt.IsZero() {
		payload["expires_at"] = expiresAt.UTC().Format(time.RFC3339)
	}
	bus.Publish(Event{Type: EventLANPairing, Data: payload})
}

func (l *LANServer) openLocked() error {
	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{l.cert.Cert},
	}
	addr4 := fmt.Sprintf("0.0.0.0:%d", l.port)
	ln4, err := net.Listen("tcp4", addr4)
	if err != nil {
		return fmt.Errorf("devices lan listen %s: %w", addr4, err)
	}
	listeners := []net.Listener{tls.NewListener(ln4, tlsCfg)}
	// Best effort IPv6 dual-stack; ignore if IPv6 is unavailable or already bound.
	if ln6, err := net.Listen("tcp6", fmt.Sprintf("[::]:%d", l.port)); err == nil {
		listeners = append(listeners, tls.NewListener(ln6, tlsCfg))
	}
	srv := &http.Server{Handler: l.handler}
	l.server = srv
	l.listeners = listeners
	for _, ln := range listeners {
		go func(ln net.Listener) { _ = srv.Serve(ln) }(ln)
	}
	return nil
}

func (l *LANServer) closeLocked() {
	if l.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = l.server.Shutdown(ctx)
		cancel()
		l.server = nil
	}
	for _, ln := range l.listeners {
		_ = ln.Close()
	}
	l.listeners = nil
}

// Stop shuts down the listener and stops any pending timers.
func (l *LANServer) Stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	l.pairingUntil = time.Time{}
	l.inboundUntil = map[string]time.Time{}
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	l.closeLocked()
}
