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
	"sync"
	"time"
)

const (
	lanCertFile = "devices-cert.pem"
	lanKeyFile  = "devices-key.pem"
	// LANIdleHold is how long the listener stays open after discover/pairing ends.
	LANIdleHold = 2 * time.Minute
)

// LANCert holds this laptop's self-signed TLS 1.3 certificate and its SHA-256
// hex fingerprint (spec 95 API §2, REQ-MDV-094).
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

// LANServer manages the TLS 1.3 LAN peer listener and its mDNS announcement.
// It stays open only while at least one link allows LAN or a discover/pairing
// hold is active (closing LANIdleHold after the last hold expires).
type LANServer struct {
	store   *Store
	cert    *LANCert
	port    int
	version string
	handler http.Handler
	mdns    *MDNSAnnouncer
	enable  bool

	mu        sync.Mutex
	server    *http.Server
	listeners []net.Listener
	holdUntil time.Time
	timer     *time.Timer
	closed    bool
}

// NewLANServer creates a LAN peer listener controller.
func NewLANServer(store *Store, cert *LANCert, port int, version string, handler http.Handler) *LANServer {
	if port <= 0 {
		port = 18301
	}
	return &LANServer{
		store:   store,
		cert:    cert,
		port:    port,
		version: version,
		handler: handler,
		enable:  true,
		mdns:    NewMDNSAnnouncer(store.SelfID(), store.Name(), version, port),
	}
}

// SetMDNSEnabled toggles mDNS announcement (tests disable it).
func (l *LANServer) SetMDNSEnabled(on bool) {
	l.mu.Lock()
	l.enable = on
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

// Hold keeps the LAN listener open for d (used during discover and pairing).
func (l *LANServer) Hold(d time.Duration) error {
	if d <= 0 {
		d = LANIdleHold
	}
	l.mu.Lock()
	until := time.Now().Add(d)
	if until.After(l.holdUntil) {
		l.holdUntil = until
	}
	if l.timer != nil {
		l.timer.Stop()
	}
	l.timer = time.AfterFunc(time.Until(l.holdUntil)+50*time.Millisecond, func() {
		_ = l.Reconcile()
	})
	l.mu.Unlock()
	return l.Reconcile()
}

// Reconcile opens or closes the listener based on linked peers and holds.
func (l *LANServer) Reconcile() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	want := l.store.AnyAllowsLAN() || time.Now().Before(l.holdUntil)
	if want && l.server == nil {
		return l.openLocked()
	}
	if !want && l.server != nil {
		l.closeLocked()
	}
	return nil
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
	if l.enable && l.mdns != nil {
		_ = l.mdns.Start()
	}
	return nil
}

func (l *LANServer) closeLocked() {
	if l.mdns != nil {
		l.mdns.Stop()
	}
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

// Stop shuts down the listener and stops any pending idle timer.
func (l *LANServer) Stop() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.closed = true
	if l.timer != nil {
		l.timer.Stop()
		l.timer = nil
	}
	l.closeLocked()
}
