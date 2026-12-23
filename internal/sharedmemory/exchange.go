package sharedmemory

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

// SyncProtocol changes when an older Lana would misread the messages below.
const SyncProtocol = 1

// batchBytes bounds the text in one message. A single larger note still goes.
const batchBytes = 1 << 20

// Answers of the other laptop that need the owner.
var (
	ErrSyncProtocol  = errors.New("the laptops use different versions of memory sync")
	ErrSyncOff       = errors.New("memory sync is off for this project")
	ErrProjectAbsent = errors.New("this project is not set up here")
)

const (
	projectOn     = "on"
	projectOff    = "off"
	projectAbsent = "absent"
	projectBroken = "broken"
)

// SyncItem is one note with every version of it.
type SyncItem struct {
	ID       string    `json:"id"`
	Versions []Version `json:"versions"`
}

// CheckRequest names the caller's projects with their digests (API-MSY-001).
type CheckRequest struct {
	Protocol int               `json:"protocol"`
	Projects map[string]string `json:"projects"`
}

type ProjectCheck struct {
	State  string `json:"state"`
	Digest string `json:"digest,omitempty"`
}

type CheckResponse struct {
	Protocol int                     `json:"protocol"`
	Projects map[string]ProjectCheck `json:"projects"`
}

// ExchangeRequest carries the changes one laptop has for the other (API-MSY-002).
type ExchangeRequest struct {
	Protocol int               `json:"protocol"`
	Project  string            `json:"project"`
	Items    []SyncItem        `json:"items,omitempty"`
	Acks     map[string]string `json:"acks,omitempty"`
	Skip     []string          `json:"skip,omitempty"`
	Reset    bool              `json:"reset,omitempty"`
}

type ExchangeResponse struct {
	Protocol int               `json:"protocol"`
	Items    []SyncItem        `json:"items,omitempty"`
	Refused  map[string]string `json:"refused,omitempty"`
	Digest   string            `json:"digest"`
}

type syncSettings struct {
	Off         bool     `json:"off"`
	ProjectsOff []string `json:"projects_off"`
}

func (s syncSettings) on(project string) bool {
	return !s.Off && !slices.Contains(s.ProjectsOff, project)
}

// loadSyncSettings answers "off" with the error when the file cannot be read:
// the owner may have turned sync off in it.
func loadSyncSettings(home string) (syncSettings, error) {
	var s syncSettings
	raw, err := os.ReadFile(syncPath(home, "settings.json"))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	if err != nil {
		return syncSettings{Off: true}, fmt.Errorf("memory sync settings: %w", err)
	}
	return s, nil
}

// SetSync turns sync on or off on this laptop, for one project or for all.
func SetSync(home, project string, on bool) error {
	unlock, err := lock(home)
	if err != nil {
		return err
	}
	defer unlock()
	s, err := loadSyncSettings(home)
	if err != nil {
		return err
	}
	if project == "" {
		s.Off = !on
	} else {
		if _, err := managedProject(home, project); err != nil {
			return err
		}
		s.ProjectsOff = slices.DeleteFunc(s.ProjectsOff, func(id string) bool { return id == project })
		if !on {
			s.ProjectsOff = append(s.ProjectsOff, project)
		}
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(syncPath(home), 0700); err != nil {
		return err
	}
	return webfiles.AtomicWriteMode(syncPath(home, "settings.json"), append(raw, '\n'), 0600)
}

// withSync runs fn on a project under the lock and then applies the result.
func withSync(home string, p Project, self Device, fn func(*catalogSync) error) error {
	unlock, err := lock(home)
	if err != nil {
		return err
	}
	defer unlock()
	s, err := openSync(home, p, self)
	if err != nil {
		return err
	}
	if fn != nil {
		if err := fn(s); err != nil {
			return err
		}
	}
	return s.commit()
}

// syncedProject checks the scope of every request: a catalog of this laptop,
// with sync on.
func syncedProject(home, id string) (Project, error) {
	p, err := managedProject(home, id)
	if errors.Is(err, ErrUnbound) {
		return p, ErrProjectAbsent
	}
	if err != nil {
		return p, err
	}
	settings, err := loadSyncSettings(home)
	if err != nil {
		return p, err
	}
	if !settings.on(id) {
		return p, ErrSyncOff
	}
	return p, nil
}

func checkItem(item SyncItem) error {
	if id, err := noteID(item.ID); err != nil || id != item.ID {
		return errors.New(heldInvalid)
	}
	if len(item.Versions) == 0 || len(item.Versions) > maxVersions {
		return errors.New(heldInvalid)
	}
	for _, v := range item.Versions {
		if len(v.Clock) == 0 || len(v.Clock) > maxClock || len(v.Change) > 64 || len(v.Device) > 64 {
			return errors.New(heldInvalid)
		}
		for actor, n := range v.Clock {
			if !validActor.MatchString(actor) || n < 1 || n > 1<<40 {
				return errors.New(heldInvalid)
			}
		}
		if v.Deleted {
			if v.Content != "" || v.Revision != "" {
				return errors.New(heldInvalid)
			}
			continue
		}
		if reason := checkNote(item.ID, v.Content); reason != "" {
			return errors.New(reason)
		}
		if revision([]byte(v.Content)) != v.Revision {
			return errors.New(heldInvalid)
		}
	}
	return nil
}

// cleanName keeps a laptop name from another machine printable and short.
func cleanName(name string) string {
	out := []rune{}
	for _, r := range name {
		if unicode.IsPrint(r) && utf8.ValidRune(r) && len(out) < 64 {
			out = append(out, r)
		}
	}
	return string(out)
}

// accept merges the notes of another laptop. It returns the digest of each note
// that it took and the reason for each that it refused.
func (s *catalogSync) accept(device string, items []SyncItem) (acks, refused map[string]string) {
	acks, refused = map[string]string{}, map[string]string{}
	for _, item := range items {
		if err := checkItem(item); err != nil {
			refused[item.ID] = err.Error()
			continue
		}
		for i := range item.Versions {
			item.Versions[i].DeviceName = cleanName(item.Versions[i].DeviceName)
		}
		rec := s.st.Notes[item.ID]
		if rec == nil {
			if len(s.st.Notes) >= 4*maxFiles || !s.fits(item) {
				refused[item.ID] = "full"
				continue
			}
			rec = &record{}
			s.st.Notes[item.ID] = rec
		} else if rec.FileRevision == "" && !s.fits(item) {
			refused[item.ID] = "full"
			continue
		}
		rec.Versions = mergeVersions(s.versions(item.ID), item.Versions)
		acks[item.ID] = digest(item.Versions)
		s.st.confirm(device, item.ID, acks[item.ID])
	}
	return acks, refused
}

// fits keeps the catalog within the number of notes that search reads.
func (s *catalogSync) fits(item SyncItem) bool {
	if !slices.ContainsFunc(item.Versions, func(v Version) bool { return !v.Deleted }) {
		return true
	}
	n := 0
	for _, rec := range s.st.Notes {
		if len(rec.Versions) > 0 && !rec.Versions[0].Deleted {
			n++
		}
	}
	return n < maxFiles
}

// batch returns waiting notes for a laptop, up to batchBytes of text.
func (s *catalogSync) batch(device string, skip map[string]bool) []SyncItem {
	var out []SyncItem
	size := 0
	for _, id := range s.st.waiting(device) {
		if skip[id] {
			continue
		}
		item := SyncItem{ID: id, Versions: s.versions(id)}
		// The text of a version is gone when the owner put a credential in
		// the file by hand. checkItem also stops a note that a newer
		// credential pattern matches.
		if checkItem(item) != nil {
			continue
		}
		for _, v := range item.Versions {
			size += len(v.Content)
		}
		if len(out) > 0 && size > batchBytes {
			break
		}
		out = append(out, item)
	}
	return out
}

func toSet(ids []string) map[string]bool {
	out := map[string]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out
}

// answerCheck tells a linked laptop whether each project it named is the same here.
func answerCheck(home string, self, from Device, in CheckRequest) (CheckResponse, []string, error) {
	out := CheckResponse{Protocol: SyncProtocol, Projects: map[string]ProjectCheck{}}
	if in.Protocol != SyncProtocol {
		return out, nil, ErrSyncProtocol
	}
	var equal []string
	for _, id := range slices.Sorted(maps.Keys(in.Projects)) {
		p, err := syncedProject(home, id)
		switch {
		case errors.Is(err, ErrProjectAbsent):
			out.Projects[id] = ProjectCheck{State: projectAbsent}
			continue
		case errors.Is(err, ErrSyncOff):
			out.Projects[id] = ProjectCheck{State: projectOff}
			continue
		case err != nil:
			return out, nil, err
		}
		err = withSync(home, p, self, func(s *catalogSync) error {
			d := s.digest()
			out.Projects[id] = ProjectCheck{State: projectOn, Digest: d}
			if d == in.Projects[id] {
				s.st.confirmAll(from.ID)
				equal = append(equal, id)
			}
			return nil
		})
		if err != nil {
			slog.Warn("memory sync", "project", id, "error", err)
			out.Projects[id] = ProjectCheck{State: projectBroken}
		}
	}
	return out, equal, nil
}

// answerExchange takes the notes of a linked laptop and returns those it lacks.
func answerExchange(home string, self, from Device, in ExchangeRequest) (ExchangeResponse, error) {
	out := ExchangeResponse{Protocol: SyncProtocol}
	if in.Protocol != SyncProtocol {
		return out, ErrSyncProtocol
	}
	p, err := syncedProject(home, in.Project)
	if err != nil {
		return out, err
	}
	err = withSync(home, p, self, func(s *catalogSync) error {
		if in.Reset {
			delete(s.st.Known, from.ID)
		}
		for id, d := range in.Acks {
			if s.st.Notes[id] != nil {
				s.st.confirm(from.ID, id, d)
			}
		}
		_, out.Refused = s.accept(from.ID, in.Items)
		skip := toSet(in.Skip)
		for id := range out.Refused {
			skip[id] = true
		}
		out.Items = s.batch(from.ID, skip)
		out.Digest = s.digest()
		return nil
	})
	return out, err
}

// ConflictVersion is one side of a conflict, for the owner to choose from.
type ConflictVersion struct {
	Revision    string    `json:"revision"`
	DeviceName  string    `json:"device_name"`
	Time        time.Time `json:"time"`
	Deleted     bool      `json:"deleted"`
	Current     bool      `json:"current"`
	Description string    `json:"description"`
	Body        string    `json:"body"`
}

// Conflicts lists the notes of a project that have more than one version.
func Conflicts(home, project string) ([]string, error) {
	if _, err := managedProject(home, project); err != nil {
		return nil, err
	}
	st, err := loadReplica(home, project)
	if err != nil || st == nil {
		return nil, err
	}
	return st.conflicts(), nil
}

func (st *replica) conflicts() []string {
	var out []string
	for id, rec := range st.Notes {
		if len(rec.Versions) > 1 {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// ReadConflict returns every version of a note, or none without a conflict.
func ReadConflict(home, project, id string) ([]ConflictVersion, error) {
	out := []ConflictVersion{}
	p, err := managedProject(home, project)
	if err != nil {
		return out, err
	}
	unlock, err := lock(home)
	if err != nil {
		return out, err
	}
	defer unlock()
	st, err := loadReplica(home, project)
	if err != nil || st == nil || st.Notes[id] == nil || len(st.Notes[id].Versions) < 2 {
		return out, err
	}
	rec := st.Notes[id]
	for _, v := range rec.Versions {
		text := v.Content
		current := v.Revision == rec.FileRevision
		if current && !v.Deleted {
			data, err := readRegular(filepath.Join(p.Directory, id+".md"), maxBytes)
			if err != nil {
				return out, err
			}
			text = string(data)
		}
		if checkNote(id, text) == heldCredential {
			return out, errSecret
		}
		c := ConflictVersion{Revision: v.name(), DeviceName: v.DeviceName, Time: v.Time, Deleted: v.Deleted, Current: current}
		if !v.Deleted {
			c.Description = parseNote(id+".md", text).Description
			if _, body, err := parseCatalogNote(id+".md", []byte(text)); err == nil {
				c.Body = body
			} else {
				c.Body = text
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// ErrStale means that a note changed after the owner looked at it.
var ErrStale = errors.New("the note changed, read the versions again")

// ResolveConflict keeps one version for every laptop. seen are the revisions
// that the owner chose from. The others are saved in .conflicts here.
func ResolveConflict(home, project, id, keep string, seen []string, self Device) error {
	p, err := managedProject(home, project)
	if err != nil {
		return err
	}
	return withSync(home, p, self, func(s *catalogSync) error {
		rec := s.st.Notes[id]
		if rec == nil || len(rec.Versions) < 2 || s.st.Held[id] != "" {
			return ErrStale
		}
		have := s.versions(id)
		names := []string{}
		var chosen *Version
		all := clock{}
		for i, v := range have {
			names = append(names, v.name())
			all = all.join(v.Clock)
			if v.name() == keep {
				chosen = &have[i]
			}
		}
		want := slices.Clone(seen)
		slices.Sort(names)
		slices.Sort(want)
		if chosen == nil || !slices.Equal(names, want) {
			return ErrStale
		}
		dir := filepath.Join(p.Directory, ".conflicts")
		for _, v := range have {
			if v.Deleted || v.name() == keep {
				continue
			}
			if v.Content == "" {
				return errors.New("the text of the other version is missing")
			}
			if err := os.MkdirAll(dir, 0700); err != nil {
				return err
			}
			if err := webfiles.AtomicWriteMode(filepath.Join(dir, id+"@"+v.Revision+".md"), []byte(v.Content), 0600); err != nil {
				return err
			}
		}
		next := *chosen
		next.Time = time.Now().UTC()
		s.stamp(&next, all, have)
		rec.Versions = []Version{next}
		return nil
	})
}
