package sharedmemory

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Sync states of a project on a linked laptop (REQ-MSY-022).
const (
	StateSynced   = "synced"
	StatePending  = "pending"
	StateOffline  = "offline"
	StateConflict = "conflict"
)

type HeldNote struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

type ConflictNote struct {
	ID          string `json:"id"`
	Description string `json:"description"`
}

type DeviceStatus struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	State    string     `json:"state"`
	Pending  int        `json:"pending"`
	LastSync *time.Time `json:"last_sync,omitempty"`
	Message  string     `json:"message"`
}

type ProjectStatus struct {
	ID        string         `json:"id"`
	Sync      bool           `json:"sync"`
	Held      []HeldNote     `json:"held"`
	Conflicts []ConflictNote `json:"conflicts"`
	Devices   []DeviceStatus `json:"devices"`
}

type OnlineDevice struct {
	Device
	Online bool `json:"online"`
}

// SyncOverview is the answer of API-MSY-010.
type SyncOverview struct {
	Enabled  bool            `json:"enabled"`
	Self     Device          `json:"self"`
	Devices  []OnlineDevice  `json:"devices"`
	Projects []ProjectStatus `json:"projects"`
}

func changes(n int) string {
	if n == 1 {
		return "1 change"
	}
	return fmt.Sprintf("%d changes", n)
}

func waits(n int) string {
	if n == 1 {
		return "waits"
	}
	return "wait"
}

// deviceStatus puts the state of one project on one laptop in words.
func deviceStatus(id string, c contact, project string, on bool, pending, conflicts int) DeviceStatus {
	pc := c.Projects[project]
	d := DeviceStatus{ID: id, Name: c.Name, Pending: pending, State: StateSynced}
	if !pc.LastSync.IsZero() {
		d.LastSync = &pc.LastSync
	}
	online := c.Online && time.Since(c.Checked) < contactLife
	switch {
	case !on:
		d.State, d.Message = StatePending, "Sync is off on this laptop, so it is not in sync."
		if pending > 0 {
			d.Message += fmt.Sprintf(" %s %s here.", changes(pending), waits(pending))
		}
	case !online:
		d.State, d.Message = StateOffline, c.Name+" is offline."
		if pending > 0 {
			d.Message += fmt.Sprintf(" %s will be sent when it is back.", changes(pending))
		}
	case c.Message != "":
		d.State, d.Message = StatePending, c.Message
	case pc.Message != "":
		d.State, d.Message = StatePending, pc.Message
	case pending > 0:
		d.State, d.Message = StatePending, fmt.Sprintf("%s %s to be sent.", changes(pending), waits(pending))
	case d.LastSync == nil:
		d.State, d.Message = StatePending, "The first sync has not finished."
	}
	if conflicts > 0 && on {
		d.State = StateConflict
		text := "1 note was changed on two laptops. Choose a version."
		if conflicts > 1 {
			text = fmt.Sprintf("%d notes were changed on two laptops. Choose a version of each.", conflicts)
		}
		d.Message = strings.TrimSpace(text + " " + d.Message)
	}
	return d
}

func (st *replica) held() []HeldNote {
	out := []HeldNote{}
	for _, id := range slices.Sorted(maps.Keys(st.Held)) {
		out = append(out, HeldNote{id, st.Held[id]})
	}
	return out
}

// Overview reads the notes again, so the counts are right at this moment.
func (v *SyncService) Overview() (SyncOverview, error) {
	settings, settingsErr := loadSyncSettings(v.Home)
	out := SyncOverview{Enabled: !settings.Off, Self: v.Self(), Devices: []OnlineDevice{}, Projects: []ProjectStatus{}}
	if settingsErr != nil {
		return out, settingsErr
	}
	ps, err := managed(v.Home)
	if err != nil {
		return out, err
	}
	peers := v.Peers()
	contacts := map[string]contact{}
	v.mu.Lock()
	for _, peer := range peers {
		c := *v.contact(peer)
		c.Projects = maps.Clone(c.Projects)
		contacts[peer.ID] = c
	}
	v.mu.Unlock()
	for _, peer := range peers {
		c := contacts[peer.ID]
		out.Devices = append(out.Devices, OnlineDevice{peer, c.Online && time.Since(c.Checked) < contactLife})
	}
	for _, p := range ps {
		status := ProjectStatus{ID: p.ID, Sync: !slices.Contains(settings.ProjectsOff, p.ID), Held: []HeldNote{}, Conflicts: []ConflictNote{}, Devices: []DeviceStatus{}}
		if len(peers) > 0 {
			err := withSync(v.Home, p, v.Self(), func(s *catalogSync) error {
				status.Held = s.st.held()
				for _, id := range s.st.conflicts() {
					// Its text may still wait to be written to the file.
					status.Conflicts = append(status.Conflicts, ConflictNote{id, parseNote(id+".md", s.versions(id)[0].Content).Description})
				}
				for _, peer := range peers {
					status.Devices = append(status.Devices, deviceStatus(peer.ID, contacts[peer.ID], p.ID, settings.on(p.ID), len(s.st.waiting(peer.ID)), len(status.Conflicts)))
				}
				return nil
			})
			if err != nil {
				status.Devices = status.Devices[:0]
				for _, peer := range peers {
					status.Devices = append(status.Devices, DeviceStatus{ID: peer.ID, Name: peer.Name, State: StatePending, Message: "Sync stopped on this laptop: " + err.Error() + "."})
				}
			}
		}
		out.Projects = append(out.Projects, status)
	}
	return out, nil
}

// SavedStatus is the state for processes other than the daemon. It reads what
// the daemon saved and changes nothing. Without linked laptops it is empty.
func SavedStatus(home, project string) ([]DeviceStatus, []string, error) {
	contacts := loadContacts(home)
	if len(contacts) == 0 || project == "" {
		return nil, nil, nil
	}
	settings, err := loadSyncSettings(home)
	if err != nil {
		return nil, nil, err
	}
	st, err := loadReplica(home, project)
	if err != nil {
		return nil, nil, err
	}
	if st == nil {
		st = &replica{}
	}
	conflicts := st.conflicts()
	var out []DeviceStatus
	for _, id := range slices.Sorted(maps.Keys(contacts)) {
		out = append(out, deviceStatus(id, contacts[id], project, settings.on(project), len(st.waiting(id)), len(conflicts)))
	}
	return out, conflicts, nil
}

func (d DeviceStatus) line() string {
	when := "never synced"
	if d.LastSync != nil {
		when = "last sync " + d.LastSync.UTC().Format("2006-01-02 15:04") + " UTC"
	}
	return strings.TrimSpace(fmt.Sprintf("%s: %s, %s. %s", d.Name, d.State, when, d.Message))
}

// StatusLines are for the terminal and for shared_memory_read with status.
func StatusLines(home, project string) ([]string, error) {
	devices, conflicts, err := SavedStatus(home, project)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range devices {
		out = append(out, d.line())
	}
	if len(conflicts) > 0 {
		out = append(out, "Conflicts: "+strings.Join(conflicts, ", "))
	}
	return out, nil
}

// staleNote warns an agent that a linked laptop may have newer notes. It is
// empty when everything is in sync.
func staleNote(home, project string) string {
	devices, _, err := SavedStatus(home, project)
	if err != nil {
		return "\n[memory sync: the state is not readable, notes may be out of date]"
	}
	var b strings.Builder
	for _, d := range devices {
		if d.State == StateSynced || d.State == StateConflict && d.LastSync != nil && time.Since(*d.LastSync) < contactLife {
			continue
		}
		when := "never synced"
		if d.LastSync != nil {
			when = "last sync " + d.LastSync.UTC().Format("2006-01-02 15:04") + " UTC"
		}
		fmt.Fprintf(&b, "\n[memory sync: %s, %s. Newer notes from there may be missing here]", d.Name, when)
	}
	return b.String()
}

// conflictNote tells an agent how to read the other versions of a note.
func conflictNote(home, project, id string) string {
	st, err := loadReplica(home, project)
	if err != nil || st == nil || st.Notes[id] == nil || len(st.Notes[id].Versions) < 2 {
		return ""
	}
	var b strings.Builder
	for _, v := range st.Notes[id].Versions[1:] {
		if v.Deleted {
			fmt.Fprintf(&b, "\n[conflict: this note was deleted on %s. The owner chooses in Lana]", v.DeviceName)
			continue
		}
		fmt.Fprintf(&b, "\n[conflict: another version was written on %s. Read it with id %s@%s. The owner chooses in Lana]", v.DeviceName, id, v.Revision)
	}
	return b.String()
}

// otherVersion finds the version of a conflict that is not in the note file.
func otherVersion(home, project, id, rev string) (string, error) {
	st, err := loadReplica(home, project)
	if err != nil {
		return "", err
	}
	if st != nil && st.Notes[id] != nil {
		for _, v := range st.Notes[id].Versions {
			if v.Revision == rev && v.Content != "" {
				return v.Content, nil
			}
		}
	}
	return "", errors.New("version unavailable, read the note by its id")
}
