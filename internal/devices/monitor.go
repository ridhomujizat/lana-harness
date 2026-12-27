package devices

import (
	"context"
	"errors"
	"os"
	"slices"
	"sync"
	"time"
)

const (
	// PollInterval is how often the monitor checks connected peers.
	PollInterval = 15 * time.Second
	// OfflineThreshold is the number of consecutive failures before a connected
	// peer disconnects automatically and waits for manual Connect.
	OfflineThreshold = 3
)

// Monitor tracks paired laptops and polls ONLY those explicitly Connected by
// the user. All peers start Disconnected on daemon startup (no auto-connect
// and no background traffic while disconnected).
type Monitor struct {
	store    *Store
	client   *Client
	bus      *Bus
	interval time.Duration
	now      func() time.Time

	// OnConnectionChange is called whenever any peer transitions between
	// connected and disconnected (used to open/close the LAN listener).
	OnConnectionChange func()

	mu     sync.RWMutex
	states map[string]*peerEntry
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type peerEntry struct {
	state     PeerState
	connected bool
	failures  int
	lost      bool      // the link broke; the owner did not disconnect it
	retried   time.Time // last try of Reconnect
}

// NewMonitor creates a Monitor wired to store, client, and event bus.
// All loaded peers begin Disconnected.
func NewMonitor(store *Store, client *Client, bus *Bus) *Monitor {
	m := &Monitor{
		store:    store,
		client:   client,
		bus:      bus,
		interval: PollInterval,
		now:      time.Now,
		states:   map[string]*peerEntry{},
	}
	if client != nil {
		client.OnUnknown = m.MarkUnlinkedRemotely
	}
	for _, p := range store.Peers() {
		m.states[p.ID] = &peerEntry{state: initialPeerState(p), connected: false}
	}
	return m
}

// SetInterval overrides the poll interval (for unit tests).
func (m *Monitor) SetInterval(d time.Duration) {
	m.mu.Lock()
	m.interval = d
	m.mu.Unlock()
}

// Start begins the background poll ticker for Connected peers only.
// It does NOT connect or poll any peer at startup.
func (m *Monitor) Start(ctx context.Context) {
	m.mu.Lock()
	if m.cancel != nil {
		m.mu.Unlock()
		return
	}
	pctx, cancel := context.WithCancel(ctx)
	m.cancel = cancel
	interval := m.interval
	m.mu.Unlock()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-pctx.Done():
				return
			case <-ticker.C:
				m.PollAll(pctx)
			}
		}
	}()
}

// Stop cancels the polling goroutine and waits for it to exit.
func (m *Monitor) Stop() {
	m.mu.Lock()
	cancel := m.cancel
	m.cancel = nil
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
}

// HasConnectedLAN reports whether any peer configured for LAN is currently connected.
func (m *Monitor) HasConnectedLAN() bool {
	peers := m.store.Peers()
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range peers {
		if normalizePeerConnection(p) != ConnectionLAN {
			continue
		}
		if entry, ok := m.states[p.ID]; ok && entry.connected {
			return true
		}
	}
	return false
}

// IsConnected reports whether peerID is currently connected.
func (m *Monitor) IsConnected(peerID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	entry, ok := m.states[peerID]
	return ok && entry.connected
}

// Connect explicitly connects to a paired peer, verifies reachability &
// identity via GET /v1/peer/status, and enables live updates while connected.
// If verification fails, the peer remains disconnected and an error is returned.
func (m *Monitor) Connect(ctx context.Context, peerID string) (PeerState, error) {
	peer, ok := m.store.FindByID(peerID)
	if !ok {
		return PeerState{}, os.ErrNotExist
	}

	// Mark connected before probing so the local LAN listener opens if needed.
	m.mu.Lock()
	entry, exists := m.states[peerID]
	if !exists {
		entry = &peerEntry{state: initialPeerState(peer)}
		m.states[peerID] = entry
	}
	prevConnected := entry.connected
	entry.connected = true
	entry.failures = 0
	m.mu.Unlock()

	if !prevConnected {
		m.notifyConnectionChange()
	}

	st, latency, err := m.client.Status(ctx, peer)
	if err != nil {
		if errors.Is(err, ErrPeerUnknown) {
			m.MarkUnlinkedRemotely(peer.ID)
			return PeerState{}, err
		}
		m.mu.Lock()
		if cur, ok := m.states[peerID]; ok {
			cur.connected = false
			cur.failures = 0
			cur.state.Connected = false
			cur.state.Status = "offline"
			cur.state.Counts = nil
		}
		m.mu.Unlock()
		if m.client != nil && m.client.Paths != nil {
			m.client.Paths.ClearLast(peerID)
		}
		m.notifyConnectionChange()
		return PeerState{}, err
	}

	_, _ = m.store.UpdatePeerName(peer.ID, st.Name)
	m.recordSuccess(peer, st, latency)
	got, _ := m.Get(peer.ID)
	return got, nil
}

// Reconnect tries to restore a link that broke while a task step runs on the
// other laptop. It does nothing for a link that the owner disconnected or did
// not connect since the start, and tries at most once per PollInterval.
func (m *Monitor) Reconnect(ctx context.Context, peerID string) bool {
	m.mu.Lock()
	entry, ok := m.states[peerID]
	if !ok || entry.connected || !entry.lost || m.now().Sub(entry.retried) < PollInterval {
		m.mu.Unlock()
		return false
	}
	entry.retried = m.now()
	m.mu.Unlock()
	_, err := m.Connect(ctx, peerID)
	return err == nil
}

// Disconnect explicitly disconnects a peer, stops polling it, and notifies
// listeners so the LAN port can close if no active LAN connections remain.
func (m *Monitor) Disconnect(peerID string) (PeerState, bool) {
	peer, ok := m.store.FindByID(peerID)
	if !ok {
		return PeerState{}, false
	}
	m.mu.Lock()
	entry, exists := m.states[peerID]
	if !exists {
		entry = &peerEntry{state: initialPeerState(peer)}
		m.states[peerID] = entry
	}
	wasConnected := entry.connected
	prev := entry.state
	entry.connected = false
	entry.lost = false
	entry.failures = 0
	next := prev
	next.Connected = false
	next.Status = "offline"
	next.Counts = nil
	entry.state = next
	m.mu.Unlock()

	if m.client != nil && m.client.Paths != nil {
		m.client.Paths.ClearLast(peerID)
	}
	if wasConnected {
		m.notifyConnectionChange()
	}
	if m.bus != nil && !prev.equalVisible(next) {
		m.bus.Publish(Event{Type: EventStatus, Data: next.statusEvent()})
	}
	return next, true
}

// PollAll checks only currently Connected peers in parallel.
func (m *Monitor) PollAll(ctx context.Context) {
	peers := m.store.Peers()
	if len(peers) == 0 {
		return
	}
	var connectedPeers []Peer
	m.mu.RLock()
	for _, p := range peers {
		if entry, ok := m.states[p.ID]; ok && entry.connected {
			connectedPeers = append(connectedPeers, p)
		}
	}
	m.mu.RUnlock()
	if len(connectedPeers) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, p := range connectedPeers {
		wg.Add(1)
		go func(peer Peer) {
			defer wg.Done()
			m.pollOne(ctx, peer)
		}(p)
	}
	wg.Wait()
}

// PollOne checks a single peer immediately if it is currently connected.
func (m *Monitor) PollOne(ctx context.Context, peerID string) {
	if !m.IsConnected(peerID) {
		return
	}
	p, ok := m.store.FindByID(peerID)
	if !ok {
		return
	}
	m.pollOne(ctx, p)
}

func (m *Monitor) pollOne(ctx context.Context, peer Peer) {
	st, latency, err := m.client.Status(ctx, peer)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, ErrPeerUnknown) {
			m.MarkUnlinkedRemotely(peer.ID)
			return
		}
		m.recordFailure(peer)
		return
	}
	_, _ = m.store.UpdatePeerName(peer.ID, st.Name)
	m.recordSuccess(peer, st, latency)
}

// MarkSuccess records a successful status check (exposed for tests).
func (m *Monitor) MarkSuccess(peer Peer, st StatusResponse, latencyMS int64) {
	m.mu.Lock()
	entry, exists := m.states[peer.ID]
	if !exists {
		entry = &peerEntry{state: initialPeerState(peer)}
		m.states[peer.ID] = entry
	}
	entry.connected = true
	m.mu.Unlock()
	m.recordSuccess(peer, st, latencyMS)
}

func (m *Monitor) recordSuccess(peer Peer, st StatusResponse, latencyMS int64) {
	now := m.now().UTC()
	missing := Missing(LocalFeatures(), st.Features)
	counts := st.Counts
	name := st.Name
	if name == "" {
		name = peer.Name
	}
	conn := normalizePeerConnection(peer)
	next := PeerState{
		ID:               peer.ID,
		Name:             name,
		Host:             peer.Host,
		LANAddr:          peer.PrimaryLANAddr(),
		CertSHA256:       peer.CertSHA256,
		LinkedAt:         peer.LinkedAt,
		Connected:        true,
		Status:           "online",
		LastSeen:         &now,
		LatencyMS:        latencyMS,
		Version:          st.Version,
		Protocol:         st.Protocol,
		Features:         slices.Clone(st.Features),
		Missing:          missing,
		Counts:           &counts,
		Connection:       conn,
		AllowInbound:     st.AllowInbound,
		UnlinkedRemotely: false,
	}

	m.mu.Lock()
	entry, exists := m.states[peer.ID]
	// Ignore late poll responses if the user disconnected while in flight.
	if exists && !entry.connected {
		m.mu.Unlock()
		return
	}
	var prev PeerState
	if exists {
		prev = entry.state
		entry.state = next
		entry.failures = 0
		entry.lost = false
	} else {
		m.states[peer.ID] = &peerEntry{state: next, connected: true}
	}
	m.mu.Unlock()

	if m.bus != nil && (!exists || !prev.equalVisible(next)) {
		m.bus.Publish(Event{Type: EventStatus, Data: next.statusEvent()})
	}
}

func (m *Monitor) recordFailure(peer Peer) {
	m.mu.Lock()
	entry, exists := m.states[peer.ID]
	if !exists || !entry.connected {
		m.mu.Unlock()
		return
	}
	prev := entry.state
	entry.failures++
	if entry.failures < OfflineThreshold {
		m.mu.Unlock()
		return
	}
	entry.connected = false
	entry.lost = true
	next := prev
	next.Connected = false
	next.Status = "offline"
	next.Counts = nil
	entry.state = next
	m.mu.Unlock()

	if m.client != nil && m.client.Paths != nil {
		m.client.Paths.ClearLast(peer.ID)
	}
	m.notifyConnectionChange()
	if m.bus != nil && !prev.equalVisible(next) {
		m.bus.Publish(Event{Type: EventStatus, Data: next.statusEvent()})
	}
}

// MarkFailed immediately disconnects peerID (e.g. when a proxied request fails
// or Wi-Fi changes) so no background reconnect runs until manual Connect.
func (m *Monitor) MarkFailed(peerID string) {
	peer, ok := m.store.FindByID(peerID)
	if !ok {
		return
	}
	m.mu.Lock()
	entry, exists := m.states[peerID]
	if !exists {
		entry = &peerEntry{state: initialPeerState(peer)}
		m.states[peerID] = entry
	}
	wasConnected := entry.connected
	prev := entry.state
	entry.lost = entry.lost || wasConnected
	entry.connected = false
	entry.failures = OfflineThreshold
	next := prev
	next.Connected = false
	next.Status = "offline"
	next.Counts = nil
	entry.state = next
	m.mu.Unlock()

	if m.client != nil && m.client.Paths != nil {
		m.client.Paths.ClearLast(peerID)
	}
	if wasConnected {
		m.notifyConnectionChange()
	}
	if m.bus != nil && !prev.equalVisible(next) {
		m.bus.Publish(Event{Type: EventStatus, Data: next.statusEvent()})
	}
}

// MarkUnlinkedRemotely disconnects peerID with unlinked_remotely=true after a
// 401 peer_unknown response.
func (m *Monitor) MarkUnlinkedRemotely(peerID string) {
	peer, ok := m.store.FindByID(peerID)
	if !ok {
		return
	}
	m.mu.Lock()
	entry, exists := m.states[peerID]
	if !exists {
		entry = &peerEntry{state: initialPeerState(peer)}
		m.states[peerID] = entry
	}
	wasConnected := entry.connected
	prev := entry.state
	entry.connected = false
	entry.lost = false
	entry.failures = OfflineThreshold
	next := prev
	next.Connected = false
	next.Status = "offline"
	next.Counts = nil
	next.UnlinkedRemotely = true
	entry.state = next
	m.mu.Unlock()

	if m.client != nil && m.client.Paths != nil {
		m.client.Paths.ClearLast(peerID)
	}
	if wasConnected {
		m.notifyConnectionChange()
	}
	if m.bus != nil && !prev.equalVisible(next) {
		m.bus.Publish(Event{Type: EventStatus, Data: next.statusEvent()})
	}
}

// AddPeer seeds disconnected monitor state for a newly paired peer.
func (m *Monitor) AddPeer(p Peer) PeerState {
	st := initialPeerState(p)
	m.mu.Lock()
	m.states[p.ID] = &peerEntry{state: st, connected: false}
	m.mu.Unlock()
	return st
}

// RemovePeer drops monitor state for an unlinked peer.
func (m *Monitor) RemovePeer(peerID string) {
	m.mu.Lock()
	entry, ok := m.states[peerID]
	wasConnected := ok && entry.connected
	delete(m.states, peerID)
	m.mu.Unlock()
	if wasConnected {
		m.notifyConnectionChange()
	}
}

// SyncPeer updates cached metadata (host, lan_addr, connection, name) after a
// manual address edit and disconnects if the peer was connected.
func (m *Monitor) SyncPeer(p Peer) PeerState {
	m.mu.Lock()
	entry, ok := m.states[p.ID]
	wasConnected := ok && entry.connected
	var prev PeerState
	if !ok {
		entry = &peerEntry{state: initialPeerState(p)}
		m.states[p.ID] = entry
	} else {
		prev = entry.state
	}
	entry.connected = false
	entry.failures = 0
	next := entry.state
	next.Name = p.Name
	next.Host = p.Host
	next.LANAddr = p.PrimaryLANAddr()
	next.CertSHA256 = p.CertSHA256
	next.Connection = normalizePeerConnection(p)
	next.Connected = false
	next.Status = "offline"
	next.Counts = nil
	entry.state = next
	m.mu.Unlock()

	if m.client != nil && m.client.Paths != nil {
		m.client.Paths.ClearLast(p.ID)
	}
	if wasConnected {
		m.notifyConnectionChange()
	}
	if m.bus != nil && (!ok || !prev.equalVisible(next)) {
		m.bus.Publish(Event{Type: EventStatus, Data: next.statusEvent()})
	}
	return next
}

// Snapshot returns public PeerState for all paired peers in store order.
func (m *Monitor) Snapshot() []PeerState {
	peers := m.store.Peers()
	out := make([]PeerState, 0, len(peers))
	m.mu.RLock()
	for _, p := range peers {
		if entry, ok := m.states[p.ID]; ok {
			st := entry.state
			st.Name = p.Name
			st.Host = p.Host
			st.LANAddr = p.PrimaryLANAddr()
			st.CertSHA256 = p.CertSHA256
			st.Connection = normalizePeerConnection(p)
			st.Connected = entry.connected
			if !entry.connected {
				st.Status = "offline"
				st.Counts = nil
			}
			if st.Missing == nil {
				st.Missing = []string{}
			}
			out = append(out, st)
		} else {
			out = append(out, initialPeerState(p))
		}
	}
	m.mu.RUnlock()
	return out
}

// Get returns the current PeerState for peerID.
func (m *Monitor) Get(peerID string) (PeerState, bool) {
	p, ok := m.store.FindByID(peerID)
	if !ok {
		return PeerState{}, false
	}
	m.mu.RLock()
	entry, exists := m.states[peerID]
	m.mu.RUnlock()
	if !exists {
		return initialPeerState(p), true
	}
	st := entry.state
	st.Name = p.Name
	st.Host = p.Host
	st.LANAddr = p.PrimaryLANAddr()
	st.CertSHA256 = p.CertSHA256
	st.Connection = normalizePeerConnection(p)
	st.Connected = entry.connected
	if !entry.connected {
		st.Status = "offline"
		st.Counts = nil
	}
	if st.Missing == nil {
		st.Missing = []string{}
	}
	return st, true
}

// Online returns snapshots of all currently connected and online peers.
func (m *Monitor) Online() []PeerState {
	all := m.Snapshot()
	out := make([]PeerState, 0, len(all))
	for _, st := range all {
		if st.Connected && st.Status == "online" {
			out = append(out, st)
		}
	}
	return out
}

// OnlineInbound returns connected online peers that advertise the tools
// feature and have allow_inbound enabled.
func (m *Monitor) OnlineInbound() []PeerState {
	all := m.Online()
	out := make([]PeerState, 0, len(all))
	for _, st := range all {
		if st.AllowInbound && HasFeature(st.Features, FeatureTools) {
			out = append(out, st)
		}
	}
	return out
}

// Subscribe proxies Bus.Subscribe for convenience.
func (m *Monitor) Subscribe() (<-chan Event, func()) {
	return m.bus.Subscribe()
}

func (m *Monitor) notifyConnectionChange() {
	if m.OnConnectionChange != nil {
		m.OnConnectionChange()
	}
}
