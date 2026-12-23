package sharedmemory

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/secretlike"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

// Spec 97: the versions of every note that this laptop knows, and what each
// linked laptop has confirmed. All functions here run under lock(home).

const (
	replicaVersion = 1
	maxVersions    = 32
	maxClock       = 4096
	// Below this many notes, an empty folder is taken for a real clean-up.
	emptyFolderLimit = 5

	heldCredential = "credential"
	heldInvalid    = "invalid"

	// DeletedRevision names a deleted version, which has no text to hash.
	DeletedRevision = "deleted"
)

var validActor = regexp.MustCompile(`^[a-z0-9]{1,32}$`)

// clock counts the changes that a version includes, per actor.
type clock map[string]int

func (c clock) includes(other clock) bool {
	for actor, n := range other {
		if c[actor] < n {
			return false
		}
	}
	return true
}

func (c clock) join(other clock) clock {
	out := maps.Clone(c)
	if out == nil {
		out = clock{}
	}
	for actor, n := range other {
		out[actor] = max(out[actor], n)
	}
	return out
}

func (c clock) String() string {
	var b strings.Builder
	for _, actor := range slices.Sorted(maps.Keys(c)) {
		fmt.Fprintf(&b, "%s:%d,", actor, c[actor])
	}
	return b.String()
}

// Version is one text of a note, or its deletion.
type Version struct {
	Clock      clock     `json:"clock"`
	Change     string    `json:"change"`
	Revision   string    `json:"revision,omitempty"`
	Device     string    `json:"device,omitempty"`
	DeviceName string    `json:"device_name,omitempty"`
	Time       time.Time `json:"time"`
	Deleted    bool      `json:"deleted,omitempty"`
	Content    string    `json:"content,omitempty"`
}

func (v Version) name() string {
	if v.Deleted {
		return DeletedRevision
	}
	return v.Revision
}

// textKey ignores who wrote the note and when, so two laptops that imported the
// same note do not get a conflict.
func (v Version) textKey() string {
	if v.Deleted {
		return DeletedRevision
	}
	if v.Content == "" {
		return "revision " + v.Revision
	}
	h, body, err := parseCatalogNote(".md", []byte(v.Content))
	if err != nil {
		return "revision " + v.Revision
	}
	raw, _ := json.Marshal([]any{strings.Join(strings.Fields(h.Description), " "), append([]string{}, h.Aliases...), h.Expires, body})
	return string(raw)
}

// compareVersions orders versions the same way on every laptop. The greatest is
// the one in the note file.
func compareVersions(a, b Version) int {
	if a.Deleted != b.Deleted {
		if a.Deleted {
			return -1
		}
		return 1
	}
	return cmp.Or(a.Time.Compare(b.Time), cmp.Compare(a.Revision, b.Revision), cmp.Compare(a.Clock.String(), b.Clock.String()))
}

// mergeVersions keeps every version that no other one includes. It gives the
// same result for any order and any number of repeats.
func mergeVersions(have, incoming []Version) []Version {
	all := slices.Concat(have, incoming)
	// Equal clocks with different texts cannot come from normal use, only from
	// copied state files. Make them differ, so that neither text is dropped.
	stamp := make([]bool, len(all))
	for i, v := range all {
		stamp[i] = slices.ContainsFunc(all, func(w Version) bool {
			return v.name() != w.name() && v.Clock.includes(w.Clock) && w.Clock.includes(v.Clock)
		})
	}
	for i := range all {
		if stamp[i] {
			all[i].Clock = all[i].Clock.join(clock{"x" + all[i].name(): 1})
		}
	}
	for {
		var kept []Version
		for i, v := range all {
			included := false
			for j, w := range all {
				if i != j && w.Clock.includes(v.Clock) && (j < i || !v.Clock.includes(w.Clock)) {
					included = true
					break
				}
			}
			if !included {
				kept = append(kept, v)
			}
		}
		all = kept
		seen := map[string]int{}
		joined := false
		for i, v := range all {
			key := v.textKey()
			first, ok := seen[key]
			if !ok {
				seen[key] = i
				continue
			}
			both := v.Clock.join(all[first].Clock)
			if compareVersions(v, all[first]) > 0 {
				all[first] = v
			}
			all[first].Clock = both
			all = slices.Delete(all, i, i+1)
			joined = true
			break
		}
		if !joined {
			slices.SortFunc(all, func(a, b Version) int { return compareVersions(b, a) })
			return all
		}
	}
}

// digest names a set of versions. Two laptops with the same digest hold the
// same versions of the note.
func digest(versions []Version) string {
	lines := make([]string, 0, len(versions))
	for _, v := range versions {
		lines = append(lines, v.Clock.String()+" "+v.name())
	}
	slices.Sort(lines)
	return hashText(strings.Join(lines, "\n"))
}

func hashText(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s)))[:24] }

type record struct {
	// Versions has the one in the file first. Its text is not repeated here.
	Versions []Version `json:"versions"`
	// File is the version that the note file was last seen to hold. An edit of
	// the file builds on it. FileRevision is empty without a file.
	File         clock  `json:"file,omitempty"`
	FileRevision string `json:"file_revision,omitempty"`
}

type replica struct {
	Version int                `json:"version"`
	Device  Device             `json:"device"`
	Notes   map[string]*record `json:"notes"`
	// Known maps a laptop and a note to the digest that laptop confirmed.
	Known map[string]map[string]string `json:"known,omitempty"`
	// Unequal remembers the digests that stayed different after a full exchange.
	Unequal map[string]string `json:"unequal,omitempty"`
	// Sources maps a note to the hash of its import source when last seen.
	Sources map[string]string `json:"sources,omitempty"`
	// Held lists note files that stay on this laptop, with the reason.
	Held map[string]string `json:"held,omitempty"`
}

func syncPath(home string, parts ...string) string {
	return filepath.Join(append([]string{home, "shared-memory", ".sync"}, parts...)...)
}

// loadReplica returns nil when this project was never synced.
func loadReplica(home, project string) (*replica, error) {
	raw, err := os.ReadFile(syncPath(home, "projects", project+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	st := &replica{}
	if err := json.Unmarshal(raw, st); err != nil {
		return nil, fmt.Errorf("memory sync data of %s: %w", project, err)
	}
	if st.Version != replicaVersion {
		return nil, fmt.Errorf("memory sync data of %s has version %d, update Lana on this laptop", project, st.Version)
	}
	return st, nil
}

// An actor belongs to one process and one home. State copied from a backup can
// therefore never make a change look like an older one.
var actors sync.Map

func newActor() string {
	var b [5]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func actorFor(home string) string {
	actor, _ := actors.LoadOrStore(home, newActor())
	return actor.(string)
}

// catalogSync is one locked pass over the notes and the sync state of a project.
type catalogSync struct {
	home   string
	dir    string
	id     string
	device Device
	st     *replica
	text   map[string]string
	saved  string // the state as it is on disk
}

// Device is a laptop, as named in Settings › Devices.
type Device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// openSync reads the state and takes in every change made to the files since
// the last pass. The caller holds lock(home).
func openSync(home string, p Project, self Device) (*catalogSync, error) {
	st, err := loadReplica(home, p.ID)
	if err != nil {
		return nil, err
	}
	first := st == nil
	if first {
		st = &replica{Version: replicaVersion}
	}
	if self.ID == "" {
		self = st.Device
	}
	st.Device = self
	if st.Notes == nil {
		st.Notes = map[string]*record{}
	}
	if st.Known == nil {
		st.Known = map[string]map[string]string{}
	}
	if st.Unequal == nil {
		st.Unequal = map[string]string{}
	}
	if st.Sources == nil {
		st.Sources = map[string]string{}
	}
	s := &catalogSync{home: home, dir: p.Directory, id: p.ID, device: self, st: st}
	if !first {
		s.saved = s.encode()
	}
	if err := s.scan(first); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *catalogSync) encode() string {
	raw, _ := json.Marshal(s.st)
	return string(raw)
}

func (s *catalogSync) save() error {
	raw := s.encode()
	if raw == s.saved {
		return nil
	}
	if err := os.MkdirAll(syncPath(s.home, "projects"), 0700); err != nil {
		return err
	}
	if err := webfiles.AtomicWriteMode(syncPath(s.home, "projects", s.id+".json"), []byte(raw), 0600); err != nil {
		return err
	}
	s.saved = raw
	return nil
}

// checkNote says why a note must not leave or enter this laptop.
func checkNote(id, text string) string {
	if len(text) > maxBytes || !utf8.ValidString(text) {
		return heldInvalid
	}
	if secretlike.Match(id + ".md " + text) {
		return heldCredential
	}
	desc := parseNote(id+".md", text).Description
	if desc == "" || utf8.RuneCountInString(desc) > 1024 {
		return heldInvalid
	}
	return ""
}

func (s *catalogSync) scan(first bool) error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	s.text = map[string]string{}
	s.st.Held = map[string]string{}
	present := map[string]bool{}
	for _, f := range entries {
		if !isNote(f) {
			continue
		}
		name := strings.TrimSuffix(f.Name(), ".md")
		present[name] = true
		if id, err := noteID(name); err != nil || id != name {
			s.st.Held[name] = heldInvalid
			continue
		}
		data, err := readRegular(filepath.Join(s.dir, f.Name()), maxBytes)
		if errors.Is(err, os.ErrNotExist) {
			delete(present, name)
			continue
		}
		if err != nil {
			s.st.Held[name] = heldInvalid
			continue
		}
		text := string(data)
		if reason := checkNote(name, text); reason != "" {
			s.st.Held[name] = reason
			continue
		}
		s.text[name] = text
		rec, rev := s.st.Notes[name], revision(data)
		if rec != nil && rec.FileRevision == rev {
			continue
		}
		if rec != nil {
			// The last pass wrote the file and stopped before it saved that.
			if i := slices.IndexFunc(rec.Versions, func(v Version) bool { return v.Revision == rev && v.Content != "" }); i >= 0 {
				rec.File, rec.FileRevision = rec.Versions[i].Clock, rev
				continue
			}
		}
		changed := time.Now()
		if info, err := f.Info(); err == nil {
			changed = info.ModTime()
		}
		s.change(name, Version{Revision: rev, Content: text, Time: changed.UTC()})
	}
	var gone []string
	archived := 0
	for id, rec := range s.st.Notes {
		if rec.FileRevision == "" || present[id] {
			continue
		}
		gone = append(gone, id)
		if _, err := os.Lstat(filepath.Join(s.dir, ".archive", id+".md")); err == nil {
			archived++
		}
	}
	// A folder that was moved away or not restored yet looks like this. Do not
	// delete every note on the other laptops because of it.
	if len(gone) >= emptyFolderLimit && len(present) == 0 && archived == 0 {
		return fmt.Errorf("all %d notes of %s are gone from %s, not syncing the deletion", len(gone), s.id, s.dir)
	}
	for _, id := range gone {
		s.change(id, Version{Deleted: true, Time: time.Now().UTC()})
	}
	if !first {
		return nil
	}
	// A note archived before the first sync must not come back from a laptop
	// that still has it.
	old, err := os.ReadDir(filepath.Join(s.dir, ".archive"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, f := range old {
		id := strings.TrimSuffix(f.Name(), ".md")
		if clean, err := noteID(id); !isNote(f) || err != nil || clean != id || present[id] {
			continue
		}
		if info, err := f.Info(); err == nil {
			s.change(id, Version{Deleted: true, Time: info.ModTime().UTC()})
		}
	}
	return nil
}

// versions returns the versions of a note with their text.
func (s *catalogSync) versions(id string) []Version {
	rec := s.st.Notes[id]
	if rec == nil {
		return nil
	}
	out := slices.Clone(rec.Versions)
	for i, v := range out {
		if text := s.text[id]; !v.Deleted && v.Content == "" && text != "" && revision([]byte(text)) == v.Revision {
			out[i].Content = text
		}
	}
	return out
}

// change records an edit made on this laptop. It includes only what the note
// file held before, never a version that waits in a conflict.
func (s *catalogSync) change(id string, v Version) {
	have := s.versions(id)
	rec := s.st.Notes[id]
	if rec == nil {
		rec = &record{}
		s.st.Notes[id] = rec
	}
	s.stamp(&v, rec.File, have)
	rec.Versions = mergeVersions(have, []Version{v})
	rec.File, rec.FileRevision = v.Clock, v.Revision
}

func (s *catalogSync) stamp(v *Version, base clock, have []Version) {
	actor, top := actorFor(s.home), 0
	for _, other := range have {
		top = max(top, other.Clock[actor])
	}
	if base[actor] != top {
		actor = newActor()
	}
	v.Clock = base.join(nil)
	v.Clock[actor]++
	v.Change = fmt.Sprintf("%s:%d", actor, v.Clock[actor])
	v.Device, v.DeviceName = s.device.ID, s.device.Name
}

// commit makes the note files match the state. The state is saved first with
// every text, so that no step in between can lose one.
func (s *catalogSync) commit() error {
	type step struct {
		id  string
		rec *record
	}
	var steps []step
	for _, id := range slices.Sorted(maps.Keys(s.st.Notes)) {
		rec := s.st.Notes[id]
		if len(rec.Versions) == 0 || s.st.Held[id] != "" {
			continue
		}
		rec.Versions = s.versions(id)
		if top := rec.Versions[0]; top.Revision == rec.FileRevision {
			rec.File = top.Clock
			rec.Versions[0].Content = ""
			continue
		}
		steps = append(steps, step{id, rec})
	}
	if err := s.save(); err != nil || len(steps) == 0 {
		return err
	}
	var failed []error
	for _, step := range steps {
		top := step.rec.Versions[0]
		path := filepath.Join(s.dir, step.id+".md")
		var err error
		if top.Deleted {
			archive := filepath.Join(s.dir, ".archive")
			if err = os.MkdirAll(archive, 0700); err == nil {
				err = os.Rename(path, filepath.Join(archive, step.id+".md"))
			}
			delete(s.text, step.id)
		} else if top.Content == "" {
			err = errors.New("text missing")
		} else if err = webfiles.AtomicWriteMode(path, []byte(top.Content), 0600); err == nil {
			s.text[step.id] = top.Content
		}
		if err != nil {
			failed = append(failed, fmt.Errorf("note %s: %w", step.id, err))
			continue
		}
		step.rec.File, step.rec.FileRevision = top.Clock, top.Revision
		step.rec.Versions[0].Content = ""
	}
	return errors.Join(append(failed, s.save())...)
}

func (s *catalogSync) digest() string {
	var b strings.Builder
	for _, id := range slices.Sorted(maps.Keys(s.st.Notes)) {
		b.WriteString(id + "=" + digest(s.st.Notes[id].Versions) + "\n")
	}
	return hashText(b.String())
}

func (st *replica) confirm(device, id, digest string) {
	if st.Known[device] == nil {
		st.Known[device] = map[string]string{}
	}
	st.Known[device][id] = digest
}

// confirmAll records that a laptop holds exactly the same versions.
func (st *replica) confirmAll(device string) {
	st.Known[device] = map[string]string{}
	for id, rec := range st.Notes {
		st.Known[device][id] = digest(rec.Versions)
	}
	delete(st.Unequal, device)
}

// waiting lists the notes with a change that a laptop has not confirmed.
func (st *replica) waiting(device string) []string {
	var out []string
	for id, rec := range st.Notes {
		if st.Known[device][id] != digest(rec.Versions) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// managed returns the projects that own a catalog on this laptop. Only these
// are ever synced.
func managed(home string) ([]Project, error) {
	ps, err := projects(home)
	if err != nil {
		return nil, err
	}
	var out []Project
	for _, p := range ps {
		if agenthome.ValidName(p.ID) && len(p.Workspaces) > 0 {
			p.Directory = filepath.Join(home, "shared-memory", p.ID)
			out = append(out, p)
		}
	}
	return out, nil
}

func managedProject(home, id string) (Project, error) {
	ps, err := managed(home)
	if err != nil {
		return Project{}, err
	}
	for _, p := range ps {
		if p.ID == id {
			return p, nil
		}
	}
	return Project{}, ErrUnbound
}
