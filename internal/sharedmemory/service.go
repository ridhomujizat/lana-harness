package sharedmemory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

// Errors a SyncTransport returns besides ErrSyncProtocol, ErrSyncOff and
// ErrProjectAbsent.
var (
	ErrDeviceOffline = errors.New("the laptop is offline")
	ErrDeviceTooOld  = errors.New("the laptop has no memory sync")
)

// SyncTransport carries the two messages to a linked laptop over its paired
// connection.
type SyncTransport interface {
	Check(ctx context.Context, device string, in CheckRequest) (CheckResponse, error)
	Exchange(ctx context.Context, device string, in ExchangeRequest) (ExchangeResponse, error)
}

const (
	lookEvery   = 3 * time.Second
	checkEvery  = 30 * time.Second
	maxBackoff  = 2 * time.Minute
	inboundLife = 90 * time.Second
	// contactLife is how long the saved contacts count. It covers the
	// slowest regular save.
	contactLife = 3 * time.Minute
	maxRounds   = 1000
)

type projectContact struct {
	LastSync time.Time `json:"last_sync,omitzero"`
	Message  string    `json:"message,omitempty"`
}

type contact struct {
	Name     string                    `json:"name"`
	Online   bool                      `json:"online"`
	Checked  time.Time                 `json:"checked"`
	Message  string                    `json:"message,omitempty"`
	Projects map[string]projectContact `json:"projects"`

	inbound time.Time
	reached bool // the last call from here got an answer
	next    time.Time
	wait    time.Duration
}

// SyncService keeps the shared memory of linked laptops the same. It runs in the
// daemon and answers the peer routes.
type SyncService struct {
	Home      string
	Self      func() Device
	Peers     func() []Device
	Transport SyncTransport
	// OnChange runs when Active or the linked laptops changed.
	OnChange func()

	wake chan struct{}

	mu       sync.Mutex
	contacts map[string]*contact
	saved    string
	savedAt  time.Time
	active   bool
	seen     string
}

// NewSyncService loads the last contacts, so that a restart keeps the times.
func NewSyncService(home string, self func() Device, peers func() []Device, t SyncTransport) *SyncService {
	v := &SyncService{Home: home, Self: self, Peers: peers, Transport: t, wake: make(chan struct{}, 1), contacts: map[string]*contact{}}
	for id, c := range loadContacts(home) {
		c.Online = false
		v.contacts[id] = &c
	}
	return v
}

func loadContacts(home string) map[string]contact {
	out := map[string]contact{}
	raw, err := os.ReadFile(syncPath(home, "contacts.json"))
	if err != nil || json.Unmarshal(raw, &out) != nil {
		return map[string]contact{}
	}
	return out
}

// Active reports whether this laptop syncs at least one project now.
func (v *SyncService) Active() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.active
}

// Wake starts a pass now, also for laptops that were offline.
func (v *SyncService) Wake() {
	v.mu.Lock()
	for _, c := range v.contacts {
		c.next, c.wait = time.Time{}, 0
	}
	v.mu.Unlock()
	select {
	case v.wake <- struct{}{}:
	default:
	}
}

// Run syncs until ctx ends. It looks for changed files every few seconds and
// asks every linked laptop twice a minute.
func (v *SyncService) Run(ctx context.Context) {
	ticker := time.NewTicker(lookEvery)
	defer ticker.Stop()
	var last string
	var checked time.Time
	for {
		v.refreshActive()
		if v.Active() {
			look := v.look()
			if look != last || time.Since(checked) >= checkEvery {
				if look != last {
					if _, err := Sync(ctx, v.Home); err != nil && ctx.Err() == nil {
						slog.Warn("memory import before sync", "error", err)
					}
				}
				last, checked = look, time.Now()
				v.Pass(ctx)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-v.wake:
			checked = time.Time{}
		}
	}
}

func (v *SyncService) refreshActive() {
	on, err := v.projects()
	if err != nil {
		slog.Warn("memory sync", "error", err)
	}
	peers := v.Peers()
	active := len(on) > 0 && len(peers) > 0
	seen := fmt.Sprint(active, peers)
	v.mu.Lock()
	changed := seen != v.seen
	v.active, v.seen = active, seen
	v.mu.Unlock()
	if changed {
		// An unlinked laptop must not be named to agents any more.
		v.forget(peers)
		v.saveContacts()
	}
	if changed && v.OnChange != nil {
		v.OnChange()
	}
}

func (v *SyncService) projects() ([]Project, error) {
	settings, err := loadSyncSettings(v.Home)
	if err != nil {
		return nil, err
	}
	ps, err := managed(v.Home)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(ps, func(p Project) bool { return !settings.on(p.ID) }), nil
}

// look describes the note files and their import sources without reading them.
func (v *SyncService) look() string {
	ps, err := v.projects()
	if err != nil {
		return err.Error()
	}
	var b strings.Builder
	fmt.Fprintln(&b, v.Peers())
	for _, p := range ps {
		b.WriteString(p.ID + "\n")
		for _, dir := range append([]string{p.Directory}, p.Imports...) {
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			b.WriteString(dir + "\n")
			for _, f := range entries {
				if info, err := f.Info(); err == nil && isNote(f) {
					fmt.Fprintf(&b, "%s %d %d\n", f.Name(), info.Size(), info.ModTime().UnixNano())
				}
			}
		}
	}
	return hashText(b.String())
}

// Pass syncs every project with every linked laptop that is due.
func (v *SyncService) Pass(ctx context.Context) {
	ps, err := v.projects()
	if err != nil {
		return
	}
	peers := v.Peers()
	v.forget(peers)
	digests := map[string]string{}
	for _, p := range ps {
		if ctx.Err() != nil {
			return
		}
		err := withSync(v.Home, p, v.Self(), func(s *catalogSync) error {
			for id := range s.st.Known {
				if !slices.ContainsFunc(peers, func(d Device) bool { return d.ID == id }) {
					delete(s.st.Known, id)
				}
			}
			digests[p.ID] = s.digest()
			return nil
		})
		if err != nil {
			delete(digests, p.ID)
			slog.Warn("memory sync", "project", p.ID, "error", err)
			v.each(func(c *contact) { c.project(p.ID, time.Time{}, "Sync stopped on this laptop: "+err.Error()+".") })
		}
	}
	var wg sync.WaitGroup
	for _, peer := range peers {
		if v.due(peer) {
			wg.Go(func() { v.syncWith(ctx, peer, ps, digests) })
		}
	}
	wg.Wait()
	v.saveContacts()
}

func (v *SyncService) each(fn func(*contact)) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, c := range v.contacts {
		fn(c)
	}
}

func (v *SyncService) forget(peers []Device) {
	v.mu.Lock()
	defer v.mu.Unlock()
	maps.DeleteFunc(v.contacts, func(id string, _ *contact) bool {
		return !slices.ContainsFunc(peers, func(d Device) bool { return d.ID == id })
	})
}

func (v *SyncService) due(peer Device) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return !time.Now().Before(v.contact(peer).next)
}

// contact is called with mu held.
func (v *SyncService) contact(peer Device) *contact {
	c := v.contacts[peer.ID]
	if c == nil {
		c = &contact{}
		v.contacts[peer.ID] = c
	}
	if c.Projects == nil {
		c.Projects = map[string]projectContact{}
	}
	c.Name = peer.Name
	return c
}

// project keeps the last sync time when synced is zero.
func (c *contact) project(id string, synced time.Time, message string) {
	if c.Projects == nil {
		c.Projects = map[string]projectContact{}
	}
	if synced.IsZero() {
		synced = c.Projects[id].LastSync
	}
	c.Projects[id] = projectContact{LastSync: synced, Message: message}
}

func (v *SyncService) note(peer Device, fn func(*contact)) {
	v.mu.Lock()
	defer v.mu.Unlock()
	fn(v.contact(peer))
}

func (v *SyncService) failed(peer Device, err error) {
	v.note(peer, func(c *contact) {
		now := time.Now().UTC()
		switch {
		case errors.Is(err, ErrDeviceTooOld):
			c.Online, c.Checked, c.wait = true, now, 0
			c.Message = "Update Lana on " + peer.Name + ". Its version cannot sync memory."
		case errors.Is(err, ErrSyncProtocol):
			c.Online, c.Checked, c.wait = true, now, 0
			c.Message = "Update Lana on both laptops. They use different versions of memory sync."
		case errors.Is(err, ErrDeviceOffline):
			// The other laptop may reach this one and not the reverse. Once this
			// one did reach it, a failure means that it went away.
			reached := c.reached
			c.reached = false
			if !reached && now.Sub(c.inbound) < inboundLife {
				c.next = now.Add(checkEvery)
				return
			}
			c.Online, c.Checked, c.Message = false, now, ""
			c.wait = min(max(2*c.wait, checkEvery), maxBackoff)
			c.next = now.Add(c.wait)
		default:
			c.Online, c.Checked, c.wait = true, now, 0
			c.Message = "Sync with " + peer.Name + " failed: " + err.Error() + "."
		}
	})
}

func (v *SyncService) syncWith(ctx context.Context, peer Device, ps []Project, digests map[string]string) {
	resp, err := v.Transport.Check(ctx, peer.ID, CheckRequest{Protocol: SyncProtocol, Projects: digests})
	if err == nil && resp.Protocol != SyncProtocol {
		err = ErrSyncProtocol
	}
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		v.failed(peer, err)
		return
	}
	v.note(peer, func(c *contact) {
		c.Online, c.Checked, c.Message = true, time.Now().UTC(), ""
		c.wait, c.next, c.reached = 0, time.Time{}, true
	})
	for _, p := range ps {
		if digests[p.ID] == "" || ctx.Err() != nil {
			continue
		}
		there := resp.Projects[p.ID]
		var err error
		var refused map[string]string
		equal := false
		switch there.State {
		case projectOn:
			equal, refused, err = v.exchange(ctx, peer, p, there.Digest)
		case projectOff:
			err = ErrSyncOff
		case projectAbsent:
			err = ErrProjectAbsent
		default:
			err = errors.New("see Settings › Devices on " + peer.Name)
		}
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, ErrDeviceOffline) || errors.Is(err, ErrSyncProtocol) {
			v.failed(peer, err)
			return
		}
		v.note(peer, func(c *contact) {
			switch {
			case errors.Is(err, ErrSyncOff):
				c.project(p.ID, time.Time{}, "Sync is off for this project on "+peer.Name+".")
			case errors.Is(err, ErrProjectAbsent):
				c.project(p.ID, time.Time{}, "Not set up on "+peer.Name+". Run lana memory init there with the project id "+p.ID+".")
			case err != nil:
				c.project(p.ID, time.Time{}, "Sync failed: "+err.Error()+".")
			case equal:
				c.project(p.ID, time.Now().UTC(), "")
			case len(refused) > 0:
				c.project(p.ID, time.Time{}, fmt.Sprintf("Not accepted: %s.", refusals(refused)))
			default:
				c.project(p.ID, time.Time{}, "")
			}
		})
	}
}

func refusals(refused map[string]string) string {
	ids := slices.Sorted(maps.Keys(refused))
	text := strings.Join(ids[:min(3, len(ids))], ", ")
	if len(ids) > 3 {
		text += fmt.Sprintf(" and %d more", len(ids)-3)
	}
	return text
}

// exchange sends and takes notes until neither laptop has anything left.
func (v *SyncService) exchange(ctx context.Context, peer Device, p Project, theirs string) (equal bool, refused map[string]string, err error) {
	refused = map[string]string{}
	mine := map[string]bool{} // notes this laptop refused
	acks := map[string]string{}
	reset := false
	for range maxRounds {
		if err := ctx.Err(); err != nil {
			return false, refused, err
		}
		req := ExchangeRequest{Protocol: SyncProtocol, Project: p.ID, Acks: acks, Skip: slices.Sorted(maps.Keys(mine)), Reset: reset}
		done := false
		err := withSync(v.Home, p, v.Self(), func(s *catalogSync) error {
			if own := s.digest(); own == theirs {
				s.st.confirmAll(peer.ID)
				equal, done = true, true
				return nil
			}
			if reset {
				delete(s.st.Known, peer.ID)
			}
			skip := maps.Clone(mine)
			for id := range refused {
				skip[id] = true
			}
			req.Items = s.batch(peer.ID, skip)
			return nil
		})
		if err != nil || done && len(acks) == 0 {
			return equal, refused, err
		}
		resp, err := v.Transport.Exchange(ctx, peer.ID, req)
		if err != nil {
			return false, refused, err
		}
		if resp.Protocol != SyncProtocol {
			return false, refused, ErrSyncProtocol
		}
		theirs, acks, equal = resp.Digest, map[string]string{}, false
		again := false
		err = withSync(v.Home, p, v.Self(), func(s *catalogSync) error {
			for _, item := range req.Items {
				if reason, bad := resp.Refused[item.ID]; bad {
					refused[item.ID] = reason
				} else {
					s.st.confirm(peer.ID, item.ID, digest(item.Versions))
				}
			}
			var bad map[string]string
			acks, bad = s.accept(peer.ID, resp.Items)
			for id, reason := range bad {
				mine[id] = true
				refused[id] = reason
			}
			if len(req.Items)+len(resp.Items) > 0 {
				return nil
			}
			// Nothing is left to send, but the notes still differ: one side
			// lost its state. Send everything once more, but only once.
			if own := s.digest(); own != theirs && !reset && s.st.Unequal[peer.ID] != own+theirs {
				s.st.Unequal[peer.ID] = own + theirs
				again = true
			}
			return nil
		})
		if err != nil {
			return false, refused, err
		}
		reset = again
		if len(req.Items)+len(resp.Items) == 0 && !again {
			err := withSync(v.Home, p, v.Self(), func(s *catalogSync) error {
				equal = s.digest() == theirs
				if equal {
					s.st.confirmAll(peer.ID)
				}
				return nil
			})
			return equal, refused, err
		}
	}
	return false, refused, errors.New("the laptops did not agree")
}

// Check answers API-MSY-001 for a linked laptop.
func (v *SyncService) Check(from Device, in CheckRequest) (CheckResponse, error) {
	out, equal, err := answerCheck(v.Home, v.Self(), from, in)
	if err != nil {
		return out, err
	}
	back := false
	v.note(from, func(c *contact) {
		now := time.Now().UTC()
		back = !c.Online
		c.inbound, c.Online, c.Checked, c.Message = now, true, now, ""
		for _, id := range equal {
			c.project(id, now, "")
		}
	})
	v.saveContacts()
	if back {
		v.Wake()
	}
	return out, nil
}

// Exchange answers API-MSY-002 for a linked laptop.
func (v *SyncService) Exchange(from Device, in ExchangeRequest) (ExchangeResponse, error) {
	return answerExchange(v.Home, v.Self(), from, in)
}

// saveContacts writes for the CLI and the agents, which run in other processes.
// Times alone are written once a minute.
func (v *SyncService) saveContacts() {
	v.mu.Lock()
	defer v.mu.Unlock()
	state := map[string]contact{}
	for id, c := range v.contacts {
		plain := *c
		plain.Checked = time.Time{}
		plain.Projects = map[string]projectContact{}
		for project, pc := range c.Projects {
			// The first sync matters, a newer time does not.
			if !pc.LastSync.IsZero() {
				pc.LastSync = time.Unix(1, 0)
			}
			plain.Projects[project] = pc
		}
		state[id] = plain
	}
	raw, _ := json.Marshal(state)
	if string(raw) == v.saved && time.Since(v.savedAt) < time.Minute {
		return
	}
	full, _ := json.Marshal(v.contacts)
	if err := os.MkdirAll(syncPath(v.Home), 0700); err != nil {
		return
	}
	if err := webfiles.AtomicWriteMode(syncPath(v.Home, "contacts.json"), full, 0600); err != nil {
		slog.Warn("memory sync contacts", "error", err)
		return
	}
	v.saved, v.savedAt = string(raw), time.Now()
}
