package devices

import (
	"slices"
	"sync"
	"time"
)

// SSE event names emitted on GET /v1/devices/stream (spec 95 API-MDV-009).
const (
	EventStatus        = "device/status"
	EventPairing       = "device/pairing"
	EventPairingClosed = "device/pairing_closed"
	EventLinked        = "device/linked"
	EventUnlinked      = "device/unlinked"
	EventLANPairing    = "device/lan_pairing"
)

// Event is one event sent to stream subscribers.
type Event struct {
	Type string `json:"type"`
	Data any    `json:"data"`
}

// Counts holds live agent and space counts reported by an online peer.
type Counts struct {
	Agents int `json:"agents"`
	Spaces int `json:"spaces"`
}

// PeerState is the secret-free public view of a linked laptop returned by
// GET /v1/devices and pushed in device/status events (spec 95 API-MDV-001).
type PeerState struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	Host             string     `json:"host"`
	LANAddr          string     `json:"lan_addr,omitempty"`
	CertSHA256       string     `json:"cert_sha256,omitempty"`
	LinkedAt         time.Time  `json:"linked_at"`
	Connected        bool       `json:"connected"`
	Status           string     `json:"status"`
	LastSeen         *time.Time `json:"last_seen,omitempty"`
	LatencyMS        int64      `json:"latency_ms,omitempty"`
	Version          string     `json:"version,omitempty"`
	Protocol         int        `json:"protocol,omitempty"`
	Features         []string   `json:"features,omitempty"`
	Missing          []string   `json:"missing"`
	Counts           *Counts    `json:"counts,omitempty"`
	Connection       string     `json:"connection"`
	AllowInbound     bool       `json:"-"`
	UnlinkedRemotely bool       `json:"unlinked_remotely,omitempty"`
}

// StatusEventData is the payload of device/status. It intentionally omits
// latency_ms and path so a path switch alone never pushes a change event
// (spec 95 REQ-MDV-096, API-MDV-009).
type StatusEventData struct {
	ID               string     `json:"id"`
	Name             string     `json:"name,omitempty"`
	Host             string     `json:"host,omitempty"`
	LANAddr          string     `json:"lan_addr,omitempty"`
	Connected        bool       `json:"connected"`
	Status           string     `json:"status"`
	LastSeen         *time.Time `json:"last_seen,omitempty"`
	Version          string     `json:"version,omitempty"`
	Features         []string   `json:"features,omitempty"`
	Missing          []string   `json:"missing"`
	Counts           *Counts    `json:"counts,omitempty"`
	Connection       string     `json:"connection"`
	UnlinkedRemotely bool       `json:"unlinked_remotely,omitempty"`
}

func (ps PeerState) statusEvent() StatusEventData {
	var counts *Counts
	if ps.Counts != nil {
		c := *ps.Counts
		counts = &c
	}
	var lastSeen *time.Time
	if ps.LastSeen != nil {
		t := *ps.LastSeen
		lastSeen = &t
	}
	missing := ps.Missing
	if missing == nil {
		missing = []string{}
	}
	return StatusEventData{
		ID:               ps.ID,
		Name:             ps.Name,
		Host:             ps.Host,
		LANAddr:          ps.LANAddr,
		Connected:        ps.Connected,
		Status:           ps.Status,
		LastSeen:         lastSeen,
		Version:          ps.Version,
		Features:         slices.Clone(ps.Features),
		Missing:          slices.Clone(missing),
		Counts:           counts,
		Connection:       ps.Connection,
		UnlinkedRemotely: ps.UnlinkedRemotely,
	}
}

func (ps PeerState) equalVisible(other PeerState) bool {
	if ps.ID != other.ID ||
		ps.Name != other.Name ||
		ps.Host != other.Host ||
		ps.LANAddr != other.LANAddr ||
		ps.Connected != other.Connected ||
		ps.Status != other.Status ||
		ps.Version != other.Version ||
		ps.Connection != other.Connection ||
		ps.AllowInbound != other.AllowInbound ||
		ps.UnlinkedRemotely != other.UnlinkedRemotely {
		return false
	}
	if !slices.Equal(ps.Features, other.Features) || !slices.Equal(ps.Missing, other.Missing) {
		return false
	}
	if (ps.Counts == nil) != (other.Counts == nil) {
		return false
	}
	if ps.Counts != nil && *ps.Counts != *other.Counts {
		return false
	}
	return true
}

// Bus broadcasts multi-device events to SSE subscribers and internal listeners
// (such as the remote-tools controller).
type Bus struct {
	mu   sync.RWMutex
	subs map[chan Event]struct{}
}

// NewBus returns an empty event bus.
func NewBus() *Bus {
	return &Bus{subs: make(map[chan Event]struct{})}
}

// Subscribe returns a buffered channel and an unsubscribe function.
func (b *Bus) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 32)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.subs, ch)
			close(ch)
			b.mu.Unlock()
		})
	}
	return ch, cancel
}

// Publish sends ev without blocking slow subscribers.
func (b *Bus) Publish(ev Event) {
	if b == nil {
		return
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}
