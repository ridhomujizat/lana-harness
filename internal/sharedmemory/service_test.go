package sharedmemory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// laptop is one home with its service. The wire between laptops goes through
// JSON, like the real one.
type laptop struct {
	t       *testing.T
	home    string
	ws      string
	self    Device
	net     *network
	service *SyncService
}

type network struct {
	laptops map[string]*laptop
	off     map[string]bool
	// lose drops answers after the other laptop took the request.
	lose func() bool
	mu   sync.Mutex
	sent []string
}

func (n *network) record(raw []byte) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, string(raw))
}

func (n *network) loses() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.lose != nil && n.lose()
}

type wire struct {
	from *laptop
}

func call[In, Out any](w wire, to string, in In, answer func(*laptop, In) (Out, error)) (Out, error) {
	var none Out
	net := w.from.net
	if net.off[to] || net.off[w.from.self.ID] {
		return none, ErrDeviceOffline
	}
	raw, _ := json.Marshal(in)
	net.record(raw)
	var copied In
	if err := json.Unmarshal(raw, &copied); err != nil {
		return none, err
	}
	out, err := answer(net.laptops[to], copied)
	if err != nil {
		return none, err
	}
	if net.loses() {
		return none, ErrDeviceOffline
	}
	raw, _ = json.Marshal(out)
	net.record(raw)
	var back Out
	return back, json.Unmarshal(raw, &back)
}

func (w wire) Check(_ context.Context, to string, in CheckRequest) (CheckResponse, error) {
	return call(w, to, in, func(l *laptop, in CheckRequest) (CheckResponse, error) { return l.service.Check(w.from.self, in) })
}

func (w wire) Exchange(_ context.Context, to string, in ExchangeRequest) (ExchangeResponse, error) {
	return call(w, to, in, func(l *laptop, in ExchangeRequest) (ExchangeResponse, error) {
		return l.service.Exchange(w.from.self, in)
	})
}

func laptops(t *testing.T, names ...string) (*network, []*laptop) {
	t.Helper()
	net := &network{laptops: map[string]*laptop{}, off: map[string]bool{}}
	var out []*laptop
	for _, name := range names {
		l := &laptop{t: t, home: t.TempDir(), ws: t.TempDir(), self: Device{"d_" + name, name}, net: net}
		l.bind("demo", l.ws)
		net.laptops[l.self.ID] = l
		out = append(out, l)
		l.restart()
	}
	return net, out
}

func (l *laptop) bind(project, ws string) {
	l.t.Helper()
	if err := Bind(l.home, ws, Project{ID: project, Readers: []string{"claude", "codex"}, Writers: []string{"claude", "codex"}}); err != nil {
		l.t.Fatal(err)
	}
}

// restart is a new daemon: a new service and, as in a new process, a new actor.
func (l *laptop) restart() {
	actors.Delete(l.home)
	l.service = NewSyncService(l.home, func() Device { return l.self }, func() []Device {
		var out []Device
		for _, id := range slices.Sorted(maps.Keys(l.net.laptops)) {
			if id != l.self.ID {
				out = append(out, l.net.laptops[id].self)
			}
		}
		return out
	}, wire{l})
}

// pass ignores the wait after a failure, like an owner's Sync now.
func (l *laptop) pass() {
	l.service.each(func(c *contact) { c.next = time.Time{} })
	l.service.Pass(context.Background())
}

func (l *laptop) client(reader string) Client { return Client{l.home, l.ws, reader} }

func (l *laptop) file(id string) string {
	return filepath.Join(l.home, "shared-memory", "demo", id+".md")
}

func (l *laptop) rev(id string) string {
	l.t.Helper()
	data, err := os.ReadFile(l.file(id))
	if err != nil {
		l.t.Fatal(err)
	}
	return revision(data)
}

func (l *laptop) write(id, body string) {
	l.t.Helper()
	in := WriteInput{ID: id, Description: "About " + id, Body: &body}
	if _, err := os.Stat(l.file(id)); err == nil {
		in.Revision = l.rev(id)
	}
	if _, err := l.client("claude").Write(in); err != nil {
		l.t.Fatal(err)
	}
}

func (l *laptop) archive(id string) {
	l.t.Helper()
	if _, err := l.client("claude").Write(WriteInput{ID: id, Revision: l.rev(id), Archive: true}); err != nil {
		l.t.Fatal(err)
	}
}

func (l *laptop) read(id string) string {
	l.t.Helper()
	text, err := l.client("codex").Read(ReadInput{ID: id})
	if err != nil {
		return err.Error()
	}
	return text
}

func (l *laptop) status() DeviceStatus {
	l.t.Helper()
	o, err := l.service.Overview()
	if err != nil {
		l.t.Fatal(err)
	}
	return o.Projects[0].Devices[0]
}

func (l *laptop) has(id, text string) {
	l.t.Helper()
	if got := l.read(id); !strings.Contains(got, text) {
		l.t.Fatalf("%s: %s does not hold %q: %s", l.self.Name, id, text, got)
	}
}

func (l *laptop) state(want string) DeviceStatus {
	l.t.Helper()
	got := l.status()
	if got.State != want {
		l.t.Fatalf("%s: state %+v, want %s", l.self.Name, got, want)
	}
	return got
}

func TestSyncReachesNewAgentOnOtherLaptop(t *testing.T) {
	t.Parallel()
	_, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	mac.write("branch", "Use a clean worktree.")
	mac.pass()
	nix.has("branch", "Use a clean worktree.")
	if text, err := nix.client("codex").Recall("which branch", ""); err != nil || !strings.Contains(text, "branch.md") {
		t.Fatal(text, err)
	}
	mac.pass()
	mac.state(StateSynced)
	if got := nix.state(StateSynced); got.LastSync == nil || got.Message != "" {
		t.Fatalf("%+v", got)
	}
	if text := nix.read("branch"); strings.Contains(text, "[memory sync") {
		t.Fatal("a synced note must not warn", text)
	}
	// An edit on the other laptop goes back, without a conflict.
	nix.write("branch", "Use development.")
	nix.pass()
	mac.has("branch", "Use development.")
	mac.pass()
	mac.state(StateSynced)
}

func TestSyncAfterOffline(t *testing.T) {
	t.Parallel()
	net, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	mac.write("shared", "one")
	mac.pass()
	net.off["d_nix"] = true
	mac.write("from-mac", "written on mac")
	nix.write("from-nix", "written on nix")
	mac.pass()
	nix.pass()
	if got := mac.state(StateOffline); got.Pending != 1 || !strings.Contains(got.Message, "1 change will be sent") {
		t.Fatalf("%+v", got)
	}
	// Agents keep reading the local copy, and see that it may be old.
	mac.has("shared", "one")
	mac.has("shared", "[memory sync: nix, last sync")
	if text, _ := mac.client("codex").Read(ReadInput{Status: true}); !strings.Contains(text, "nix: offline") {
		t.Fatal(text)
	}
	mac.restart()
	nix.restart()
	delete(net.off, "d_nix")
	nix.pass()
	for _, l := range ls {
		l.has("from-mac", "written on mac")
		l.has("from-nix", "written on nix")
		l.pass()
		l.state(StateSynced)
	}
}

func conflicted(t *testing.T) (*network, *laptop, *laptop) {
	t.Helper()
	net, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	mac.write("note", "base")
	mac.pass()
	net.off["d_nix"] = true
	mac.write("note", "mac text")
	mac.pass()
	time.Sleep(2 * time.Millisecond)
	nix.write("note", "nix text")
	nix.pass()
	delete(net.off, "d_nix")
	mac.pass()
	nix.pass()
	return net, mac, nix
}

func conflictTexts(t *testing.T, l *laptop) []string {
	t.Helper()
	vs, err := ReadConflict(l.home, "demo", "note")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, v := range vs {
		out = append(out, v.DeviceName+"="+v.Body)
	}
	slices.Sort(out)
	return out
}

func TestConflictKeepsBothUntilTheOwnerChooses(t *testing.T) {
	t.Parallel()
	_, mac, nix := conflicted(t)
	for _, l := range []*laptop{mac, nix} {
		l.state(StateConflict)
		if got := conflictTexts(t, l); !slices.Equal(got, []string{"mac=mac text", "nix=nix text"}) {
			t.Fatal(l.self.Name, got)
		}
		text := l.read("note")
		if !strings.Contains(text, "nix text") || !strings.Contains(text, "[conflict: another version was written on mac") {
			t.Fatal(text)
		}
		_, id, _ := strings.Cut(text, "Read it with id ")
		id, _, _ = strings.Cut(id, ". ")
		l.has(id, "mac text")
	}
	// Agents may go on editing. The other version stays.
	mac.write("note", "nix text, edited on mac")
	mac.pass()
	mac.write("note", "nix text, edited again")
	mac.pass()
	nix.pass()
	for _, l := range []*laptop{mac, nix} {
		if got := conflictTexts(t, l); !slices.Equal(got, []string{"mac=mac text", "mac=nix text, edited again"}) {
			t.Fatal(l.self.Name, got)
		}
	}
	vs, err := ReadConflict(nix.home, "demo", "note")
	if err != nil {
		t.Fatal(err)
	}
	seen := []string{vs[0].Revision, vs[1].Revision}
	keep := vs[1]
	if keep.Current {
		t.Fatal("the file version comes first")
	}
	if err := ResolveConflict(nix.home, "demo", "note", keep.Revision, seen[:1], nix.self); !errors.Is(err, ErrStale) {
		t.Fatal("a choice without seeing every version", err)
	}
	if err := ResolveConflict(nix.home, "demo", "note", keep.Revision, seen, nix.self); err != nil {
		t.Fatal(err)
	}
	nix.pass()
	mac.pass()
	for _, l := range []*laptop{mac, nix} {
		l.has("note", "mac text")
		l.state(StateSynced)
		if got := conflictTexts(t, l); len(got) != 0 {
			t.Fatal(got)
		}
	}
	saved, err := os.ReadFile(filepath.Join(nix.home, "shared-memory", "demo", ".conflicts", "note@"+vs[0].Revision+".md"))
	if err != nil || !strings.Contains(string(saved), "edited again") {
		t.Fatal(string(saved), err)
	}
}

func TestSameTextIsNoConflict(t *testing.T) {
	t.Parallel()
	_, ls := laptops(t, "mac", "nix")
	ls[0].write("note", "the same")
	time.Sleep(2 * time.Millisecond)
	ls[1].write("note", "the same")
	for range 2 {
		ls[0].pass()
		ls[1].pass()
	}
	ls[0].state(StateSynced)
	ls[1].state(StateSynced)
	if ls[0].rev("note") != ls[1].rev("note") {
		t.Fatal("the files differ")
	}
}

func TestDeletionStaysDeleted(t *testing.T) {
	t.Parallel()
	net, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	mac.write("old", "gone soon")
	mac.write("hand", "removed by hand")
	mac.pass()
	net.off["d_nix"] = true
	mac.archive("old")
	if err := os.Remove(mac.file("hand")); err != nil {
		t.Fatal(err)
	}
	mac.pass()
	mac.restart()
	delete(net.off, "d_nix")
	for range 3 {
		nix.pass()
		mac.pass()
	}
	for _, l := range ls {
		for _, id := range []string{"old", "hand"} {
			if _, err := os.Stat(l.file(id)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal(l.self.Name, id, "came back", err)
			}
		}
		l.state(StateSynced)
	}
	if _, err := os.Stat(filepath.Join(nix.home, "shared-memory", "demo", ".archive", "old.md")); err != nil {
		t.Fatal("the other laptop keeps the archived text", err)
	}
	// The note can be made again, and that is copied too.
	if err := os.WriteFile(nix.file("hand"), []byte("---\ndescription: Hand\n---\n\nback"), 0600); err != nil {
		t.Fatal(err)
	}
	nix.pass()
	mac.has("hand", "back")
}

func TestDeleteAgainstEditKeepsTheEdit(t *testing.T) {
	t.Parallel()
	net, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	mac.write("note", "base")
	mac.pass()
	net.off["d_nix"] = true
	nix.write("note", "edited")
	nix.pass()
	time.Sleep(2 * time.Millisecond)
	mac.archive("note")
	mac.pass()
	delete(net.off, "d_nix")
	mac.pass()
	nix.pass()
	for _, l := range ls {
		l.has("note", "edited")
		l.has("note", "deleted on mac")
		l.state(StateConflict)
	}
	vs, _ := ReadConflict(mac.home, "demo", "note")
	if err := ResolveConflict(mac.home, "demo", "note", DeletedRevision, []string{vs[0].Revision, DeletedRevision}, mac.self); err != nil {
		t.Fatal(err)
	}
	mac.pass()
	for _, l := range ls {
		if _, err := os.Stat(l.file("note")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(l.self.Name, err)
		}
	}
}

func TestRetryAfterLostAnswers(t *testing.T) {
	t.Parallel()
	net, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	for i := range 20 {
		mac.write(fmt.Sprintf("mac-%d", i), "m")
		nix.write(fmt.Sprintf("nix-%d", i), "n")
	}
	n := 0
	net.lose = func() bool { n++; return n%2 == 0 }
	for range 6 {
		mac.pass()
		mac.restart()
	}
	net.lose = nil
	mac.pass()
	nix.pass()
	for _, l := range ls {
		notes, err := Load(filepath.Join(l.home, "shared-memory", "demo"))
		if err != nil || len(notes) != 40 {
			t.Fatal(l.self.Name, len(notes), err)
		}
		l.state(StateSynced)
		if ids, _ := Conflicts(l.home, "demo"); len(ids) != 0 {
			t.Fatal("a retry made a conflict", ids)
		}
	}
}

func TestSwitchOffKeepsChangesHere(t *testing.T) {
	t.Parallel()
	net, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	mac.write("note", "one")
	mac.pass()
	for _, project := range []string{"demo", ""} {
		if err := SetSync(mac.home, project, false); err != nil {
			t.Fatal(err)
		}
		net.sent = nil
		mac.write("note", "secret plan "+project)
		mac.pass()
		nix.pass()
		if strings.Contains(strings.Join(net.sent, ""), "secret plan") {
			t.Fatal("sent with sync off")
		}
		if got := mac.state(StatePending); got.Pending != 1 || !strings.Contains(got.Message, "not in sync") {
			t.Fatalf("%+v", got)
		}
		if got := nix.state(StatePending); !strings.Contains(got.Message, "off for this project on mac") {
			t.Fatalf("%+v", got)
		}
		nix.write("other", "from nix "+project)
		nix.pass()
		if _, err := os.Stat(mac.file("other")); project == "demo" && err == nil {
			t.Fatal("received with sync off")
		}
		if err := SetSync(mac.home, project, true); err != nil {
			t.Fatal(err)
		}
		mac.pass()
		nix.has("note", "secret plan "+project)
		mac.has("other", "from nix "+project)
		mac.pass()
		mac.state(StateSynced)
	}
	if err := SetSync(mac.home, "unknown", false); !errors.Is(err, ErrUnbound) {
		t.Fatal(err)
	}
}

func TestProjectsStayApart(t *testing.T) {
	t.Parallel()
	net, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	private := t.TempDir()
	mac.bind("client-work", private)
	body := "only for the client"
	if _, err := (Client{mac.home, private, "claude"}).Write(WriteInput{ID: "client", Description: "Client", Body: &body}); err != nil {
		t.Fatal(err)
	}
	mac.write("note", "one")
	mac.pass()
	nix.pass()
	if strings.Contains(strings.Join(net.sent, ""), body) {
		t.Fatal("sent a project that the other laptop does not have")
	}
	o, err := mac.service.Overview()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range o.Projects {
		if p.ID == "client-work" && (p.Devices[0].State != StatePending || !strings.Contains(p.Devices[0].Message, "Not set up on nix")) {
			t.Fatalf("%+v", p)
		}
	}
	// A laptop cannot push into a project that this one does not have, or
	// has with sync off.
	push := ExchangeRequest{Protocol: SyncProtocol, Project: "client-work"}
	if _, err := nix.service.Exchange(mac.self, push); !errors.Is(err, ErrProjectAbsent) {
		t.Fatal(err)
	}
	nix.bind("client-work", t.TempDir())
	mac.pass()
	if _, err := os.Stat(filepath.Join(nix.home, "shared-memory", "client-work", "client.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(nix.file("client")); err == nil {
		t.Fatal("a note landed in another project")
	}
}

func TestPrivateAndSecretStayHere(t *testing.T) {
	t.Parallel()
	net, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	mac.write("note", "fine")
	mac.write("deploy", "fine at first")
	mac.pass()
	root := filepath.Join(mac.home, "shared-memory")
	key := "ghp_" + strings.Repeat("a1B2", 8)
	for path, text := range map[string]string{
		filepath.Join(root, "preferences.md"):            "private preference",
		filepath.Join(mac.home, "agents", "MEMORY.md"):   "private agent memory",
		filepath.Join(root, "demo", "MEMORY.md"):         "private index",
		filepath.Join(root, "demo", ".hidden.md"):        "private hidden",
		filepath.Join(root, "demo", "deploy.md"):         "---\ndescription: Deploy\n---\n\n" + key,
		filepath.Join(root, "demo", "fresh.md"):          "---\ndescription: Fresh\n---\n\n" + key,
		filepath.Join(root, "demo", "no-description.md"): "private draft",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		mac.pass()
		nix.pass()
	}
	all := strings.Join(net.sent, "")
	for _, word := range []string{"private", key, mac.ws, mac.home} {
		if strings.Contains(all, word) {
			t.Fatalf("%q was sent", word)
		}
	}
	nix.has("deploy", "fine at first")
	o, _ := mac.service.Overview()
	want := []HeldNote{{"deploy", heldCredential}, {"fresh", heldCredential}, {"no-description", heldInvalid}}
	if !slices.Equal(o.Projects[0].Held, want) {
		t.Fatalf("%+v", o.Projects[0].Held)
	}
	// An edit from the other laptop does not replace the held text.
	nix.write("deploy", "edited on nix")
	nix.pass()
	if data, _ := os.ReadFile(mac.file("deploy")); !strings.Contains(string(data), key) {
		t.Fatal("the held text is gone")
	}
	if err := os.WriteFile(mac.file("deploy"), []byte("---\ndescription: Deploy\n---\n\ncleaned"), 0600); err != nil {
		t.Fatal(err)
	}
	mac.pass()
	if ids, _ := Conflicts(mac.home, "demo"); !slices.Equal(ids, []string{"deploy"}) {
		t.Fatal(ids)
	}
	// The receiver checks for itself.
	text := "---\ndescription: Bad\n---\n\n" + key
	bad := func(id string, change func(*Version)) SyncItem {
		v := Version{Clock: clock{"a": 1}, Revision: revision([]byte(text)), Content: text}
		change(&v)
		return SyncItem{ID: id, Versions: []Version{v}}
	}
	clean := func(v *Version) {
		v.Content = "---\ndescription: Good\n---\n\nx"
		v.Revision = revision([]byte(v.Content))
	}
	resp, err := nix.service.Exchange(mac.self, ExchangeRequest{Protocol: SyncProtocol, Project: "demo", Items: []SyncItem{
		bad("key", func(*Version) {}),
		bad("../../escape", clean),
		bad("Upper", clean),
		bad("mismatch", func(v *Version) { clean(v); v.Revision = "x" }),
		bad("clock", func(v *Version) { clean(v); v.Clock = clock{"no/good": 1} }),
		{ID: "empty"},
	}})
	if err != nil || len(resp.Refused) != 6 || resp.Refused["key"] != heldCredential {
		t.Fatalf("%+v %v", resp.Refused, err)
	}
}

func TestIncompatibleVersionsChangeNothing(t *testing.T) {
	t.Parallel()
	_, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	mac.write("note", "one")
	if _, err := nix.service.Check(mac.self, CheckRequest{Protocol: 2}); !errors.Is(err, ErrSyncProtocol) {
		t.Fatal(err)
	}
	if _, err := nix.service.Exchange(mac.self, ExchangeRequest{Protocol: 2, Project: "demo"}); !errors.Is(err, ErrSyncProtocol) {
		t.Fatal(err)
	}
	mac.service.Transport = failing{ErrDeviceTooOld}
	mac.pass()
	if got := mac.state(StatePending); got.Pending != 1 || !strings.Contains(got.Message, "Update Lana on nix") {
		t.Fatalf("%+v", got)
	}
	// Data of a newer Lana on this laptop is left alone.
	path := syncPath(mac.home, "projects", "demo.json")
	newer := `{"version":9,"notes":{}}`
	if err := os.WriteFile(path, []byte(newer), 0600); err != nil {
		t.Fatal(err)
	}
	mac.service.Transport = wire{mac}
	mac.pass()
	if got := mac.state(StatePending); !strings.Contains(got.Message, "update Lana on this laptop") {
		t.Fatalf("%+v", got)
	}
	if data, _ := os.ReadFile(path); string(data) != newer {
		t.Fatal("rewritten")
	}
}

type failing struct{ err error }

func (f failing) Check(context.Context, string, CheckRequest) (CheckResponse, error) {
	return CheckResponse{}, f.err
}

func (f failing) Exchange(context.Context, string, ExchangeRequest) (ExchangeResponse, error) {
	return ExchangeResponse{}, f.err
}

func TestEmptyFolderIsNotADeletion(t *testing.T) {
	t.Parallel()
	_, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	for i := range emptyFolderLimit {
		mac.write(fmt.Sprintf("n%d", i), "text")
	}
	mac.pass()
	dir := filepath.Dir(mac.file("x"))
	if err := os.Rename(dir, dir+"-moved"); err != nil {
		t.Fatal(err)
	}
	mac.pass()
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	mac.pass()
	nix.pass()
	nix.has("n0", "text")
	if got := mac.status(); !strings.Contains(got.Message, "not syncing the deletion") {
		t.Fatalf("%+v", got)
	}
}

func TestLostStateHeals(t *testing.T) {
	t.Parallel()
	_, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	mac.write("note", "one")
	nix.write("other", "two")
	mac.pass()
	nix.pass()
	if err := os.Remove(syncPath(nix.home, "projects", "demo.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(nix.file("note")); err != nil {
		t.Fatal(err)
	}
	nix.restart()
	for range 2 {
		mac.pass()
		nix.pass()
	}
	nix.has("note", "one")
	mac.state(StateSynced)
	nix.state(StateSynced)
}

func TestStoppedBeforeTheFileIsWritten(t *testing.T) {
	t.Parallel()
	_, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	mac.write("note", "one")
	mac.pass()
	mac.write("note", "two")
	dir := filepath.Dir(nix.file("note"))
	if err := os.Chmod(dir, 0500); err != nil {
		t.Fatal(err)
	}
	mac.pass()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	nix.has("note", "one")
	nix.restart()
	nix.pass()
	mac.pass()
	for _, l := range ls {
		l.has("note", "two")
		l.state(StateSynced)
	}
}

func TestImportDoesNotOverwriteAnotherLaptop(t *testing.T) {
	t.Parallel()
	_, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	folder := t.TempDir()
	source := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(folder, "note.md"), []byte("---\ndescription: About note\n---\n\n"+body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	imported := func() {
		t.Helper()
		if _, err := Sync(context.Background(), nix.home); err != nil {
			t.Fatal(err)
		}
	}
	source("from claude")
	if err := AddImport(nix.home, nix.ws, folder); err != nil {
		t.Fatal(err)
	}
	nix.pass()
	imported()
	nix.pass()
	mac.has("note", "from claude")
	source("from claude, newer")
	imported()
	nix.pass()
	mac.has("note", "from claude, newer")

	// The old source text must not undo the edit of the other laptop.
	data, _ := os.ReadFile(mac.file("note"))
	if err := os.WriteFile(mac.file("note"), []byte(strings.Replace(string(data), "newer", "edited on mac", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	mac.pass()
	imported()
	nix.has("note", "edited on mac")

	// Both changed: two versions, and the source keeps one of them up to date.
	for _, body := range []string{"claude again", "claude once more"} {
		source(body)
		imported()
		nix.pass()
	}
	got := conflictTexts(t, mac)
	if len(got) != 2 || !strings.Contains(strings.Join(got, "|"), "edited on mac") || !strings.Contains(strings.Join(got, "|"), "claude once more") {
		t.Fatal(got)
	}
}

func TestServiceRunsByItself(t *testing.T) {
	t.Parallel()
	net, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { mac.service.Run(ctx); close(done) }()
	_ = net
	time.Sleep(100 * time.Millisecond)
	mac.write("note", "one")
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(nix.file("note")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("not sent")
		}
	}
	cancel()
	<-done
}

// Any order of edits, deletions, lost answers and restarts on three laptops
// ends in the same notes, and no text disappears that nobody edited away.
func TestLaptopsAgreeWhateverHappens(t *testing.T) {
	for seed := range uint64(25) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			agree(t, seed)
		})
	}
}

func agree(t *testing.T, seed uint64) {
	rng := rand.New(rand.NewPCG(seed, 1))
	net, ls := laptops(t, "a", "b", "c")
	net.lose = func() bool { return rng.IntN(4) == 0 }
	live := map[string]bool{}
	current := func(l *laptop, id string) string {
		data, err := os.ReadFile(l.file(id))
		if err != nil {
			return ""
		}
		_, body, _ := strings.Cut(string(data), "\n---\n\n")
		return body
	}
	for step := range 60 {
		l := ls[rng.IntN(len(ls))]
		id := fmt.Sprintf("n%d", rng.IntN(3))
		switch rng.IntN(8) {
		case 0, 1, 2:
			text := fmt.Sprintf("text %d", step)
			delete(live, current(l, id))
			live[text] = true
			if err := os.WriteFile(l.file(id), []byte("---\ndescription: "+id+"\n---\n\n"+text), 0600); err != nil {
				t.Fatal(err)
			}
			// The daemon looks at the files before anything else can
			// change them.
			net.off[l.self.ID] = true
			l.pass()
			delete(net.off, l.self.ID)
		case 3:
			delete(live, current(l, id))
			_ = os.Remove(l.file(id))
		case 4:
			l.restart()
		case 5:
			net.off = map[string]bool{ls[rng.IntN(len(ls))].self.ID: true}
		default:
			l.pass()
		}
	}
	net.off, net.lose = map[string]bool{}, nil
	for range 4 {
		for _, l := range ls {
			l.pass()
		}
	}
	var want string
	for _, l := range ls {
		st, err := loadReplica(l.home, "demo")
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]bool{}
		for id, rec := range st.Notes {
			for _, v := range rec.Versions {
				if v.Deleted {
					continue
				}
				text := v.Content
				if text == "" {
					data, _ := os.ReadFile(l.file(id))
					text = string(data)
				}
				_, body, _ := strings.Cut(text, "\n---\n\n")
				got[body] = true
			}
		}
		if !maps.Equal(got, live) {
			t.Fatalf("seed %d: %s holds %v, want %v", seed, l.self.Name, got, live)
		}
		s := &catalogSync{st: st}
		if d := s.digest(); want == "" {
			want = d
		} else if d != want {
			t.Fatalf("seed %d: %s differs", seed, l.self.Name)
		}
	}
}

func TestOfflineShowsAtOnce(t *testing.T) {
	t.Parallel()
	net, ls := laptops(t, "mac", "nix")
	mac, nix := ls[0], ls[1]
	mac.pass()
	nix.pass()
	net.off["d_nix"] = true
	mac.pass()
	mac.state(StateOffline)
	// Only the other laptop can reach this one: it is online all the same.
	delete(net.off, "d_nix")
	nix.pass()
	mac.service.Transport = failing{ErrDeviceOffline}
	mac.pass()
	mac.state(StateSynced)
}
