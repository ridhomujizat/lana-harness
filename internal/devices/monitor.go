package devices

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"
)

const (
	// PollInterval is how often the monitor checks every linked peer (REQ-MDV-020).
	PollInterval = 15 * time.Second
	// OfflineThreshold is the number of consecutive failures before marking Offline.
	OfflineThreshold = 3
)

// Monitor polls linked laptops every 15s and tracks their online state,
// capabilities, counts, and last_seen timestamps.
type Monitor struct {
	store    *Store
	client   *Client
	bus      *Bus
	interval time.Duration
	now      func() time.Time

	mu     sync.RWMutex
	states map[string]*peerEntry
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

type peerEntry struct {
	state    PeerState
	failures int
}

// NewMonitor creates a Monitor wired to store, client, and event bus.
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
		m.states[p.ID] = &peerEntry{state: initialPeerState(p)}
	}
	return m
}

// SetInterval overrides the poll interval (for unit tests).
func (m *Monitor) SetInterval(d time.Duration) {
	m.mu.Lock()
	m.interval = d
	m.mu.Unlock()
}

// Start runs an immediate check and begins polling until ctx or Stop cancels it.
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
		m.PollAll(pctx)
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

// PollAll checks all linked peers in parallel.
func (m *Monitor) PollAll(ctx context.Context) {
	peers := m.store.Peers()
	if len(peers) == 0 {
		return
	}
	var wg sync.WaitGroup
	for _, p := range peers {
		wg.Add(1)
		go func(peer Peer) {
			defer wg.Done()
			m.pollOne(ctx, peer)
		}(p)
	}
	wg.Wait()
}

// PollOne checks a single peer immediately (e.g. after linking or changing connection).
func (m *Monitor) PollOne(ctx context.Context, peerID string) {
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
	// Silently refresh peer's dynamic LAN addresses and ts.net name (REQ-MDV-095).
	_, _ = m.store.UpdatePeerMeta(peer.ID, st.Name, st.TSHost, st.LANAddrs, st.LANPort)
	m.recordSuccess(peer, st, latency)
}

// MarkSuccess records a successful status check (exposed for tests and pairing).
func (m *Monitor) MarkSuccess(peer Peer, st StatusResponse, latencyMS int64) {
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
	host := normalizeHost(st.TSHost)
	if host == "" {
		host = peer.Host
	}
	conn := peer.Connection
	if conn == "" {
		conn = ConnectionAuto
	}
	next := PeerState{
		ID:               peer.ID,
		Name:             name,
		Host:             host,
		LinkedAt:         peer.LinkedAt,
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
	var prev PeerState
	if exists {
		prev = entry.state
		entry.state = next
		entry.failures = 0
	} else {
		m.states[peer.ID] = &peerEntry{state: next}
	}
	m.mu.Unlock()

	if m.bus != nil && (!exists || !prev.equalVisible(next)) {
		m.bus.Publish(Event{Type: EventStatus, Data: next.statusEvent()})
	}
}

func (m *Monitor) recordFailure(peer Peer) {
	m.mu.Lock()
	entry, exists := m.states[peer.ID]
	if !exists {
		entry = &peerEntry{state: initialPeerState(peer)}
		m.states[peer.ID] = entry
	}
	prev := entry.state
	entry.failures++
	if entry.failures < OfflineThreshold {
		m.mu.Unlock()
		return
	}
	next := prev
	next.Status = "offline"
	next.Counts = nil
	entry.state = next
	m.mu.Unlock()

	if m.bus != nil && !prev.equalVisible(next) {
		m.bus.Publish(Event{Type: EventStatus, Data: next.statusEvent()})
	}
}

// MarkFailed immediately marks peerID Offline (e.g. when a proxied request
// fails to connect on all allowed paths, REQ-MDV-020).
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
	prev := entry.state
	entry.failures = OfflineThreshold
	next := prev
	next.Status = "offline"
	next.Counts = nil
	entry.state = next
	m.mu.Unlock()

	if m.bus != nil && !prev.equalVisible(next) {
		m.bus.Publish(Event{Type: EventStatus, Data: next.statusEvent()})
	}
}

// MarkUnlinkedRemotely marks peerID Offline with unlinked_remotely=true after
// a 401 peer_unknown response.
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
	prev := entry.state
	entry.failures = OfflineThreshold
	next := prev
	next.Status = "offline"
	next.Counts = nil
	next.UnlinkedRemotely = true
	entry.state = next
	m.mu.Unlock()

	if m.bus != nil && !prev.equalVisible(next) {
		m.bus.Publish(Event{Type: EventStatus, Data: next.statusEvent()})
	}
}

// AddPeer seeds monitor state for a newly linked peer and returns its state.
func (m *Monitor) AddPeer(p Peer) PeerState {
	st := initialPeerState(p)
	m.mu.Lock()
	m.states[p.ID] = &peerEntry{state: st}
	m.mu.Unlock()
	return st
}

// RemovePeer drops monitor state for an unlinked peer.
func (m *Monitor) RemovePeer(peerID string) {
	m.mu.Lock()
	delete(m.states, peerID)
	m.mu.Unlock()
}

// UpdateConnection updates the cached connection mode and emits device/status
// if changed.
func (m *Monitor) UpdateConnection(peerID, mode string) (PeerState, bool) {
	m.mu.Lock()
	entry, ok := m.states[peerID]
	if !ok {
		m.mu.Unlock()
		return PeerState{}, false
	}
	prev := entry.state
	next := prev
	next.Connection = mode
	entry.state = next
	m.mu.Unlock()

	if m.bus != nil && !prev.equalVisible(next) {
		m.bus.Publish(Event{Type: EventStatus, Data: next.statusEvent()})
	}
	return next, true
}

// Snapshot returns public PeerState for all linked peers in store order.
func (m *Monitor) Snapshot() []PeerState {
	peers := m.store.Peers()
	out := make([]PeerState, 0, len(peers))
	m.mu.RLock()
	for _, p := range peers {
		if entry, ok := m.states[p.ID]; ok {
			st := entry.state
			st.Name = p.Name
			if p.Host != "" {
				st.Host = p.Host
			}
			st.Connection = p.Connection
			if st.Connection == "" {
				st.Connection = ConnectionAuto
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
	if p.Host != "" {
		st.Host = p.Host
	}
	st.Connection = p.Connection
	if st.Connection == "" {
		st.Connection = ConnectionAuto
	}
	if st.Missing == nil {
		st.Missing = []string{}
	}
	return st, true
}

// Online returns snapshots of all currently online peers.
func (m *Monitor) Online() []PeerState {
	all := m.Snapshot()
	out := make([]PeerState, 0, len(all))
	for _, st := range all {
		if st.Status == "online" {
			out = append(out, st)
		}
	}
	return out
}

// OnlineInbound returns online peers that advertise the tools feature and
// have allow_inbound enabled.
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
