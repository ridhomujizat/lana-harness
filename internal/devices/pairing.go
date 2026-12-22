package devices

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"
)

const (
	// PairTTL is how long a pairing code stays valid (spec 95 REQ-MDV-013).
	PairTTL = 5 * time.Minute
	// PairMaxTries is the maximum wrong code attempts before cancellation.
	PairMaxTries = 5
	// PairRateLimit caps incoming pair/start requests in PairRateWindow.
	PairRateLimit  = 5
	PairRateWindow = 10 * time.Minute
)

// Pair close reasons emitted in device/pairing_closed (spec 95 API-MDV-009).
const (
	CloseLinked       = "linked"
	CloseDeclined     = "declined"
	CloseExpired      = "expired"
	CloseCancelled    = "cancelled"
	CloseTooManyTries = "too_many_tries"
)

// PairError carries a structured API error code and optional details.
type PairError struct {
	Code    string
	Status  int
	Message string
	Details map[string]any
}

func (e *PairError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

// IncomingPairRequest is an incoming pairing request shown on this laptop.
type IncomingPairRequest struct {
	ID               string    `json:"id"`
	FromID           string    `json:"-"`
	FromName         string    `json:"from_name"`
	FromHost         string    `json:"from_host"`
	FromLogin        string    `json:"from_login"`
	FromVer          string    `json:"-"`
	FromLAN          bool      `json:"from_lan,omitempty"`
	FromCertSHA256   string    `json:"from_cert_sha256,omitempty"`
	TargetCertSHA256 string    `json:"target_cert_sha256,omitempty"`
	Code             string    `json:"code"`
	ExpiresAt        time.Time `json:"expires_at"`
	tries            int
}

// OutgoingPairRequest tracks the single outgoing pairing request.
type OutgoingPairRequest struct {
	ID         string    `json:"request_id"`
	PeerID     string    `json:"peer_id,omitempty"`
	PeerName   string    `json:"peer_name"`
	Connection string    `json:"connection"`
	Host       string    `json:"host,omitempty"`
	LANAddr    string    `json:"lan_addr,omitempty"`
	CertSHA256 string    `json:"cert_sha256,omitempty"`
	ExpiresAt  time.Time `json:"expires_at"`
}

// PairFrom describes the initiator in POST /v1/peer/pair/start.
type PairFrom struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Version    string `json:"version"`
	CertSHA256 string `json:"cert_sha256,omitempty"`
}

// PairFinishInput is the body of POST /v1/peer/pair/finish (spec 95 API-MDV-043).
type PairFinishInput struct {
	RequestID  string   `json:"request_id"`
	Code       string   `json:"code"`
	Secret     string   `json:"secret"`
	CertSHA256 string   `json:"cert_sha256,omitempty"`
	TSHost     string   `json:"ts_host,omitempty"`
	LANAddrs   []string `json:"lan_addrs,omitempty"`
	LANPort    int      `json:"lan_port,omitempty"`
}

// PairManager manages incoming and outgoing pairing state.
type PairManager struct {
	store *Store
	bus   *Bus
	now   func() time.Time

	mu       sync.Mutex
	incoming *IncomingPairRequest
	outgoing *OutgoingPairRequest
	starts   []time.Time
	notify   func(IncomingPairRequest)
}

// NewPairManager creates a PairManager bound to store and event bus.
func NewPairManager(store *Store, bus *Bus) *PairManager {
	return &PairManager{
		store: store,
		bus:   bus,
		now:   time.Now,
	}
}

// SetNotifier registers an optional system notification callback for new
// incoming pairing requests.
func (pm *PairManager) SetNotifier(fn func(IncomingPairRequest)) {
	pm.mu.Lock()
	pm.notify = fn
	pm.mu.Unlock()
}

// SetClock overrides time.Now for unit tests.
func (pm *PairManager) SetClock(fn func() time.Time) {
	pm.mu.Lock()
	pm.now = fn
	pm.mu.Unlock()
}

// StartIncoming validates and opens an incoming pairing request (API-MDV-042).
func (pm *PairManager) StartIncoming(from PairFrom, login string, fromLAN bool, targetCertSHA256 string) (IncomingPairRequest, error) {
	if from.ID == "" {
		return IncomingPairRequest{}, &PairError{Code: "bad_input", Status: 422, Message: "device id is required"}
	}
	if _, exists := pm.store.FindByID(from.ID); exists {
		return IncomingPairRequest{}, &PairError{Code: "already_linked", Status: 409, Message: "This laptop is already linked."}
	}

	pm.mu.Lock()
	now := pm.now().UTC()
	pm.expireIncomingLocked(now)

	// Sliding window rate limit: 5 starts per 10 minutes.
	cutoff := now.Add(-PairRateWindow)
	kept := pm.starts[:0]
	for _, ts := range pm.starts {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	pm.starts = kept
	if len(pm.starts) >= PairRateLimit {
		pm.mu.Unlock()
		return IncomingPairRequest{}, &PairError{Code: "too_many_requests", Status: 429, Message: "Too many link requests. Try again in a few minutes."}
	}
	if pm.incoming != nil {
		pm.mu.Unlock()
		return IncomingPairRequest{}, &PairError{Code: "pair_pending", Status: 409, Message: "Another link request is already open on this laptop."}
	}

	id, err := newPairID()
	if err != nil {
		pm.mu.Unlock()
		return IncomingPairRequest{}, err
	}
	code, err := newPairCode()
	if err != nil {
		pm.mu.Unlock()
		return IncomingPairRequest{}, err
	}
	req := &IncomingPairRequest{
		ID:               id,
		FromID:           from.ID,
		FromName:         from.Name,
		FromHost:         normalizeHost(from.Host),
		FromLogin:        login,
		FromVer:          from.Version,
		FromLAN:          fromLAN,
		FromCertSHA256:   from.CertSHA256,
		TargetCertSHA256: targetCertSHA256,
		Code:             code,
		ExpiresAt:        now.Add(PairTTL),
	}
	pm.incoming = req
	pm.starts = append(pm.starts, now)
	notify := pm.notify
	copyReq := *req
	pm.mu.Unlock()

	if pm.bus != nil {
		pm.bus.Publish(Event{Type: EventPairing, Data: map[string]any{"request": copyReq}})
	}
	if notify != nil {
		go notify(copyReq)
	}
	return copyReq, nil
}

// IncomingRequests returns active (non-expired) incoming requests.
func (pm *PairManager) IncomingRequests() []IncomingPairRequest {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.expireIncomingLocked(pm.now().UTC())
	if pm.incoming == nil {
		return []IncomingPairRequest{}
	}
	return []IncomingPairRequest{*pm.incoming}
}

// DeclineIncoming declines an active incoming request by id.
func (pm *PairManager) DeclineIncoming(id string) bool {
	pm.mu.Lock()
	pm.expireIncomingLocked(pm.now().UTC())
	if pm.incoming == nil || pm.incoming.ID != id {
		pm.mu.Unlock()
		return false
	}
	pm.incoming = nil
	pm.mu.Unlock()
	if pm.bus != nil {
		pm.bus.Publish(Event{Type: EventPairingClosed, Data: map[string]any{"id": id, "reason": CloseDeclined}})
	}
	return true
}

// CancelIncoming cancels an active incoming request (called when initiator cancels).
func (pm *PairManager) CancelIncoming(id string) bool {
	pm.mu.Lock()
	pm.expireIncomingLocked(pm.now().UTC())
	if pm.incoming == nil || pm.incoming.ID != id {
		pm.mu.Unlock()
		return false
	}
	pm.incoming = nil
	pm.mu.Unlock()
	if pm.bus != nil {
		pm.bus.Publish(Event{Type: EventPairingClosed, Data: map[string]any{"id": id, "reason": CloseCancelled}})
	}
	return true
}

// FinishIncoming verifies the 6-digit code, stores the new peer, and returns
// the newly minted SecretIn (which the caller stores as its SecretOut).
func (pm *PairManager) FinishIncoming(in PairFinishInput) (Peer, string, error) {
	pm.mu.Lock()
	now := pm.now().UTC()
	if pm.incoming == nil {
		pm.mu.Unlock()
		return Peer{}, "", &PairError{Code: "pair_cancelled", Status: 410, Message: "The link request is no longer active."}
	}
	if pm.incoming.ID != in.RequestID {
		pm.mu.Unlock()
		return Peer{}, "", &PairError{Code: "not_found", Status: 404, Message: "Link request not found."}
	}
	if !now.Before(pm.incoming.ExpiresAt) {
		id := pm.incoming.ID
		pm.incoming = nil
		pm.mu.Unlock()
		if pm.bus != nil {
			pm.bus.Publish(Event{Type: EventPairingClosed, Data: map[string]any{"id": id, "reason": CloseExpired}})
		}
		return Peer{}, "", &PairError{Code: "pair_expired", Status: 410, Message: "The code expired."}
	}
	if subtle.ConstantTimeCompare([]byte(cleanCode(in.Code)), []byte(pm.incoming.Code)) != 1 {
		pm.incoming.tries++
		left := PairMaxTries - pm.incoming.tries
		if left <= 0 {
			id := pm.incoming.ID
			pm.incoming = nil
			pm.mu.Unlock()
			if pm.bus != nil {
				pm.bus.Publish(Event{Type: EventPairingClosed, Data: map[string]any{"id": id, "reason": CloseTooManyTries}})
			}
			return Peer{}, "", &PairError{Code: "pair_cancelled", Status: 410, Message: "Too many wrong codes. Start a new link request."}
		}
		pm.mu.Unlock()
		return Peer{}, "", &PairError{
			Code:    "invalid_code",
			Status:  401,
			Message: "That code does not match.",
			Details: map[string]any{"tries_left": left},
		}
	}
	if in.Secret == "" {
		pm.mu.Unlock()
		return Peer{}, "", &PairError{Code: "bad_input", Status: 422, Message: "secret is required"}
	}
	req := *pm.incoming
	pm.incoming = nil
	pm.mu.Unlock()

	secretIn, err := NewSecret()
	if err != nil {
		return Peer{}, "", err
	}
	conn := ConnectionTailscale
	var host string
	var lanAddrs []string
	var lanPort int
	var certPin string
	if req.FromLAN {
		conn = ConnectionLAN
		lanAddrs = dedupStrings(in.LANAddrs)
		lanPort = in.LANPort
		certPin = in.CertSHA256
	} else {
		host = normalizeHost(in.TSHost)
		if host == "" {
			host = normalizeHost(req.FromHost)
		}
	}
	peer := Peer{
		ID:         req.FromID,
		Name:       req.FromName,
		Host:       host,
		Login:      req.FromLogin,
		LinkedAt:   now,
		SecretIn:   secretIn,
		SecretOut:  in.Secret,
		Connection: conn,
		LANAddrs:   lanAddrs,
		LANPort:    lanPort,
		CertSHA256: certPin,
	}
	if err := pm.store.Add(peer); err != nil {
		return Peer{}, "", err
	}
	if pm.bus != nil {
		pm.bus.Publish(Event{Type: EventPairingClosed, Data: map[string]any{"id": req.ID, "reason": CloseLinked}})
		pm.bus.Publish(Event{Type: EventLinked, Data: map[string]any{"peer": initialPeerState(peer)}})
	}
	return peer, secretIn, nil
}

// BeginOutgoing reserves the single outgoing pairing slot.
func (pm *PairManager) BeginOutgoing(req OutgoingPairRequest) error {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	now := pm.now().UTC()
	if pm.outgoing != nil && !now.Before(pm.outgoing.ExpiresAt) {
		pm.outgoing = nil
	}
	if pm.outgoing != nil {
		return &PairError{Code: "pair_pending", Status: 409, Message: "A link request is already waiting for a code."}
	}
	cp := req
	pm.outgoing = &cp
	return nil
}

// Outgoing returns the active outgoing request matching id.
func (pm *PairManager) Outgoing(id string) (OutgoingPairRequest, bool) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if pm.outgoing == nil || pm.outgoing.ID != id {
		return OutgoingPairRequest{}, false
	}
	if !pm.now().UTC().Before(pm.outgoing.ExpiresAt) {
		pm.outgoing = nil
		return OutgoingPairRequest{}, false
	}
	return *pm.outgoing, true
}

// ClearOutgoing releases the outgoing pairing slot if its id matches (or id == "").
func (pm *PairManager) ClearOutgoing(id string) (OutgoingPairRequest, bool) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	if pm.outgoing == nil || (id != "" && pm.outgoing.ID != id) {
		return OutgoingPairRequest{}, false
	}
	cp := *pm.outgoing
	pm.outgoing = nil
	return cp, true
}

// HasPending reports whether either an incoming or outgoing pairing request is active.
func (pm *PairManager) HasPending() bool {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	now := pm.now().UTC()
	pm.expireIncomingLocked(now)
	if pm.outgoing != nil && !now.Before(pm.outgoing.ExpiresAt) {
		pm.outgoing = nil
	}
	return pm.incoming != nil || pm.outgoing != nil
}

func (pm *PairManager) expireIncomingLocked(now time.Time) {
	if pm.incoming == nil || now.Before(pm.incoming.ExpiresAt) {
		return
	}
	id := pm.incoming.ID
	pm.incoming = nil
	if pm.bus != nil {
		go pm.bus.Publish(Event{Type: EventPairingClosed, Data: map[string]any{"id": id, "reason": CloseExpired}})
	}
}

func initialPeerState(p Peer) PeerState {
	conn := normalizePeerConnection(p)
	return PeerState{
		ID:         p.ID,
		Name:       p.Name,
		Host:       p.Host,
		LANAddr:    p.PrimaryLANAddr(),
		CertSHA256: p.CertSHA256,
		LinkedAt:   p.LinkedAt,
		Connected:  false,
		Status:     "offline",
		Missing:    []string{},
		Connection: conn,
	}
}

func newPairID() (string, error) {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "pr_" + hex.EncodeToString(b[:]), nil
}

func newPairCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func cleanCode(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			out = append(out, s[i])
		}
	}
	return string(out)
}

// IsPairError checks whether err is a *PairError with the given code.
func IsPairError(err error, code string) bool {
	var pe *PairError
	return errors.As(err, &pe) && pe.Code == code
}
