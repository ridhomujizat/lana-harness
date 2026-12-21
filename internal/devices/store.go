package devices

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// StoreVersion is the schema version of devices.json.
const StoreVersion = 1

// Connection modes for a linked laptop (spec 95 REQ-MDV-090).
const (
	ConnectionAuto      = "auto"
	ConnectionLAN       = "lan"
	ConnectionTailscale = "tailscale"
)

// ValidConnection reports whether mode is one of auto, lan, or tailscale.
func ValidConnection(mode string) bool {
	switch mode {
	case ConnectionAuto, ConnectionLAN, ConnectionTailscale:
		return true
	}
	return false
}

// AllowsLAN reports whether a connection mode may use the home-network listener.
func AllowsLAN(mode string) bool {
	return mode == "" || mode == ConnectionAuto || mode == ConnectionLAN
}

// AllowsTailscale reports whether a connection mode may use Tailscale Serve.
func AllowsTailscale(mode string) bool {
	return mode == "" || mode == ConnectionAuto || mode == ConnectionTailscale
}

// Peer is one linked laptop stored in devices.json (spec 95 API §2).
// Secrets are never returned by owner HTTP routes or written to logs.
type Peer struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Host       string    `json:"host"`
	Login      string    `json:"login,omitempty"`
	LinkedAt   time.Time `json:"linked_at"`
	SecretIn   string    `json:"secret_in"`
	SecretOut  string    `json:"secret_out"`
	Connection string    `json:"connection"`
	LANAddrs   []string  `json:"lan_addrs,omitempty"`
	LANPort    int       `json:"lan_port,omitempty"`
	CertSHA256 string    `json:"cert_sha256,omitempty"`
}

func (p Peer) clone() Peer {
	c := p
	if p.LANAddrs != nil {
		c.LANAddrs = slices.Clone(p.LANAddrs)
	}
	if c.Connection == "" {
		c.Connection = ConnectionAuto
	}
	return c
}

type storeFile struct {
	Version int    `json:"version"`
	SelfID  string `json:"self_id"`
	Name    string `json:"name,omitempty"`
	Peers   []Peer `json:"peers"`
}

// Store persists devices.json with mode 0600 and atomic temp+rename writes.
type Store struct {
	path string

	mu     sync.RWMutex
	selfID string
	name   string
	peers  []Peer
}

// OpenStore loads path (missing file = empty store with a fresh self_id).
// A corrupt file returns an error without overwriting it.
func OpenStore(path string) (*Store, error) {
	s := &Store{path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("devices store: read %s: %w", path, err)
		}
		id, err := newDeviceID()
		if err != nil {
			return nil, err
		}
		s.selfID = id
		s.name = defaultDeviceName()
		return s, nil
	}
	var f storeFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("devices store: parse %s: %w", path, err)
	}
	if f.SelfID == "" {
		id, err := newDeviceID()
		if err != nil {
			return nil, err
		}
		f.SelfID = id
	}
	if f.Name == "" {
		f.Name = defaultDeviceName()
	}
	s.selfID = f.SelfID
	s.name = f.Name
	s.peers = make([]Peer, 0, len(f.Peers))
	for _, p := range f.Peers {
		s.peers = append(s.peers, p.clone())
	}
	return s, nil
}

// Path returns the backing file path.
func (s *Store) Path() string { return s.path }

// SelfID returns this laptop's stable device id ("d_" + 8 hex).
func (s *Store) SelfID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.selfID
}

// Name returns this laptop's display name.
func (s *Store) Name() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.name
}

// SetName updates this laptop's stored display name and saves devices.json.
func (s *Store) SetName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("devices store: empty name")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := s.name
	s.name = name
	if err := s.saveLocked(); err != nil {
		s.name = prev
		return err
	}
	return nil
}

// Peers returns a snapshot copy of all linked peers.
func (s *Store) Peers() []Peer {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Peer, len(s.peers))
	for i, p := range s.peers {
		out[i] = p.clone()
	}
	return out
}

// FindByID returns the peer with the given id.
func (s *Store) FindByID(id string) (Peer, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.peers {
		if p.ID == id {
			return p.clone(), true
		}
	}
	return Peer{}, false
}

// FindByHost returns the peer whose ts.net host matches host (case-insensitive,
// trailing dot ignored).
func (s *Store) FindByHost(host string) (Peer, bool) {
	want := normalizeHost(host)
	if want == "" {
		return Peer{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.peers {
		if normalizeHost(p.Host) == want {
			return p.clone(), true
		}
	}
	return Peer{}, false
}

// FindBySecret matches secret against every peer's SecretIn in constant time.
func (s *Store) FindBySecret(secret string) (Peer, bool) {
	if secret == "" {
		return Peer{}, false
	}
	got := []byte(secret)
	s.mu.RLock()
	defer s.mu.RUnlock()
	var matched *Peer
	for i := range s.peers {
		want := []byte(s.peers[i].SecretIn)
		if len(want) == 0 {
			continue
		}
		if subtle.ConstantTimeCompare(got, want) == 1 && matched == nil {
			matched = &s.peers[i]
		}
	}
	if matched == nil {
		return Peer{}, false
	}
	return matched.clone(), true
}

// Add inserts or replaces a peer by ID and persists atomically (0600).
func (s *Store) Add(p Peer) error {
	if p.ID == "" {
		return errors.New("devices store: peer id is required")
	}
	if p.Connection == "" {
		p.Connection = ConnectionAuto
	}
	if !ValidConnection(p.Connection) {
		return fmt.Errorf("devices store: invalid connection mode %q", p.Connection)
	}
	if p.LinkedAt.IsZero() {
		p.LinkedAt = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := slices.Clone(s.peers)
	replaced := false
	for i := range s.peers {
		if s.peers[i].ID == p.ID {
			s.peers[i] = p.clone()
			replaced = true
			break
		}
	}
	if !replaced {
		s.peers = append(s.peers, p.clone())
	}
	if err := s.saveLocked(); err != nil {
		s.peers = prev
		return err
	}
	return nil
}

// Remove deletes the peer with id. It returns (true, nil) if removed.
func (s *Store) Remove(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := -1
	for i := range s.peers {
		if s.peers[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, nil
	}
	prev := slices.Clone(s.peers)
	s.peers = append(s.peers[:idx], s.peers[idx+1:]...)
	if err := s.saveLocked(); err != nil {
		s.peers = prev
		return false, err
	}
	return true, nil
}

// UpdateConnection changes a peer's connection mode (auto|lan|tailscale).
func (s *Store) UpdateConnection(id, mode string) (Peer, error) {
	if !ValidConnection(mode) {
		return Peer{}, fmt.Errorf("devices store: invalid connection mode %q", mode)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.peers {
		if s.peers[i].ID == id {
			prev := s.peers[i].Connection
			s.peers[i].Connection = mode
			if err := s.saveLocked(); err != nil {
				s.peers[i].Connection = prev
				return Peer{}, err
			}
			return s.peers[i].clone(), nil
		}
	}
	return Peer{}, os.ErrNotExist
}

// UpdatePeerMeta refreshes a peer's dynamic fields (name, host, lan_addrs,
// lan_port) only when something actually changed, saving atomically if so.
func (s *Store) UpdatePeerMeta(id, name, host string, lanAddrs []string, lanPort int) (bool, error) {
	host = normalizeHost(host)
	cleanAddrs := dedupStrings(lanAddrs)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.peers {
		if s.peers[i].ID != id {
			continue
		}
		p := &s.peers[i]
		changed := false
		prev := p.clone()
		if name != "" && p.Name != name {
			p.Name = name
			changed = true
		}
		if host != "" && normalizeHost(p.Host) != host {
			p.Host = host
			changed = true
		}
		if len(cleanAddrs) > 0 && !slices.Equal(p.LANAddrs, cleanAddrs) {
			p.LANAddrs = cleanAddrs
			changed = true
		}
		if lanPort >= 1024 && lanPort <= 65535 && p.LANPort != lanPort {
			p.LANPort = lanPort
			changed = true
		}
		if !changed {
			return false, nil
		}
		if err := s.saveLocked(); err != nil {
			s.peers[i] = prev
			return false, err
		}
		return true, nil
	}
	return false, nil
}

// AnyAllowsLAN reports whether at least one linked peer may use the LAN path.
func (s *Store) AnyAllowsLAN() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.peers {
		if AllowsLAN(p.Connection) {
			return true
		}
	}
	return false
}

func (s *Store) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return fmt.Errorf("devices store: mkdir: %w", err)
	}
	f := storeFile{
		Version: StoreVersion,
		SelfID:  s.selfID,
		Name:    s.name,
		Peers:   s.peers,
	}
	if f.Peers == nil {
		f.Peers = []Peer{}
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("devices store: marshal: %w", err)
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(s.path), ".devices-*.tmp")
	if err != nil {
		return fmt.Errorf("devices store: create temp: %w", err)
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("devices store: chmod temp: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("devices store: write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return fmt.Errorf("devices store: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("devices store: close temp: %w", err)
	}
	if err := os.Rename(tmpPath, s.path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("devices store: rename: %w", err)
	}
	return nil
}

// NewSecret returns a random 32-byte base64url secret (no padding).
func NewSecret() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func newDeviceID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "d_" + hex.EncodeToString(b[:]), nil
}

func defaultDeviceName() string {
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		if runtime.GOOS == "darwin" {
			return "Mac"
		}
		return "Linux laptop"
	}
	host = strings.TrimSuffix(strings.TrimSpace(host), ".local")
	return host
}

func normalizeHost(h string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(h)), ".")
}

func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if _, ok := seen[s]; ok {
			continue
		}
		seen[s] = struct{}{}
		out = append(out, s)
	}
	return out
}
