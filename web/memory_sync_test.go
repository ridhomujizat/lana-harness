package web

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/devices"
	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

type memoryLaptop struct {
	s      *Server
	rt     *DevicesRuntime
	client sharedmemory.Client
	cookie *http.Cookie
	csrf   string
}

// linkedMemoryLaptops are two daemons linked over the LAN, with real TLS, pins
// and secrets, and the same project on both. Neither is connected.
func linkedMemoryLaptops(t *testing.T) (a, b *memoryLaptop) {
	t.Helper()
	daemon := func(name string) *memoryLaptop {
		s, rt := newTestDaemonForDevices(t, name+".tail.ts.net", "nadia@github")
		if err := rt.Store.SetName(name); err != nil {
			t.Fatal(err)
		}
		home := filepath.Dir(rt.Store.Path())
		rt.Memory = NewMemorySync(home, rt.Store, rt.Client)
		c := sharedmemory.Client{Home: home, Workspace: t.TempDir(), Reader: "claude"}
		if err := sharedmemory.Bind(home, c.Workspace, sharedmemory.Project{ID: "demo", Readers: []string{"claude"}, Writers: []string{"claude"}}); err != nil {
			t.Fatal(err)
		}
		return &memoryLaptop{s: s, rt: rt, client: c}
	}
	a, b = daemon("mac"), daemon("nix")
	ab, _ := devices.NewSecret()
	ba, _ := devices.NewSecret()
	link := func(from, to *memoryLaptop, in, out string) {
		srv := httptest.NewUnstartedServer(to.s.PeerLANHandler())
		srv.TLS = tlsConfigFor(to.rt.Cert)
		srv.StartTLS()
		t.Cleanup(srv.Close)
		ip, port, err := devices.ParseLANAddr(strings.TrimPrefix(srv.URL, "https://"))
		if err != nil {
			t.Fatal(err)
		}
		if err := from.rt.Store.Add(devices.Peer{ID: to.rt.Store.SelfID(), Name: to.rt.Store.Name(), SecretIn: in, SecretOut: out,
			Connection: devices.ConnectionLAN, LANAddrs: []string{ip}, LANPort: port, CertSHA256: to.rt.Cert.Fingerprint}); err != nil {
			t.Fatal(err)
		}
	}
	link(a, b, ba, ab)
	link(b, a, ab, ba)
	return a, b
}

func (l *memoryLaptop) write(t *testing.T, id, body, revision string) {
	t.Helper()
	if _, err := l.client.Write(sharedmemory.WriteInput{ID: id, Description: "About " + id, Body: &body, Revision: revision}); err != nil {
		t.Fatal(err)
	}
}

func tlsConfigFor(cert *devices.LANCert) *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{cert.Cert}}
}

func TestMemorySyncOverThePairedConnection(t *testing.T) {
	a, b := linkedMemoryLaptops(t)
	ctx := context.Background()
	a.write(t, "branch", "Use a clean worktree.", "")
	a.rt.Memory.Pass(ctx)
	got, err := b.client.Read(sharedmemory.ReadInput{ID: "branch"})
	if err != nil || !strings.Contains(got, "clean worktree") {
		t.Fatal(got, err)
	}
	// Sync does not connect the laptop, and does not disconnect it on failure.
	if a.rt.Monitor.IsConnected(b.rt.Store.SelfID()) || b.rt.LAN.PeerRoutesOpen() {
		t.Fatal("sync opened the other peer routes")
	}
	peer, _ := a.rt.Store.FindByID(b.rt.Store.SelfID())
	if _, _, err := a.rt.Client.Status(ctx, peer); err == nil || !strings.Contains(err.Error(), "only syncs shared memory") {
		t.Fatal("status must wait for Connect", err)
	}
	if _, err := b.rt.LAN.AllowPairing(time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.rt.Client.Status(ctx, peer); err != nil {
		t.Fatal(err)
	}
}

func TestMemorySyncNeedsTheSecret(t *testing.T) {
	_, b := linkedMemoryLaptops(t)
	b.write(t, "note", "text", "")
	for _, path := range []string{"check", "exchange"} {
		body := `{"protocol":1,"project":"demo","projects":{"demo":""}}`
		for name, handler := range map[string]http.Handler{"lan": b.s.PeerLANHandler(), "main": b.s.Handler()} {
			for _, auth := range []string{"", "Lana-Peer wrong"} {
				req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:18300/v1/peer/memory/"+path, strings.NewReader(body))
				req.Header.Set("Authorization", auth)
				rr := httptest.NewRecorder()
				handler.ServeHTTP(rr, req)
				if rr.Code != http.StatusUnauthorized || strings.Contains(rr.Body.String(), "text") {
					t.Fatalf("%s %s %q: %d %s", name, path, auth, rr.Code, rr.Body)
				}
			}
		}
	}
	// The owner routes need the owner's sign-in.
	for _, route := range []string{"GET /v1/memory/sync", "PUT /v1/memory/sync", "POST /v1/memory/sync/now", "GET /v1/memory/sync/conflict", "POST /v1/memory/sync/resolve"} {
		method, path, _ := strings.Cut(route, " ")
		rr := httptest.NewRecorder()
		b.s.Handler().ServeHTTP(rr, httptest.NewRequest(method, "http://127.0.0.1:18300"+path, nil))
		if rr.Code == http.StatusOK || rr.Code == http.StatusAccepted {
			t.Fatal(route, rr.Code)
		}
	}
}

func TestMemorySyncWithOlderLana(t *testing.T) {
	a, b := linkedMemoryLaptops(t)
	b.rt.Memory = nil
	old := httptest.NewUnstartedServer(http.NotFoundHandler())
	old.TLS = tlsConfigFor(b.rt.Cert)
	old.StartTLS()
	defer old.Close()
	if _, err := a.rt.Store.UpdateAddress(b.rt.Store.SelfID(), "", strings.TrimPrefix(old.URL, "https://"), 0); err != nil {
		t.Fatal(err)
	}
	a.write(t, "note", "text", "")
	a.rt.Memory.Pass(context.Background())
	o, err := a.rt.Memory.Overview()
	if err != nil {
		t.Fatal(err)
	}
	if d := o.Projects[0].Devices[0]; d.State != sharedmemory.StatePending || d.Pending != 1 || !strings.Contains(d.Message, "Update Lana on nix") {
		t.Fatalf("%+v", d)
	}
}

func TestMemorySyncOwnerRoutes(t *testing.T) {
	a, b := linkedMemoryLaptops(t)
	for _, l := range []*memoryLaptop{a, b} {
		s, cookie, csrf := newLoggedInSessionServer(t, newFakeKnowledgeBackend())
		s.SetDevices(l.rt)
		l.s, l.cookie, l.csrf = s, cookie, csrf
	}
	do := func(l *memoryLaptop, method, path, body string, want int, out any) {
		t.Helper()
		rr := serveAuth(l.s, sessionTestRequest(method, "/v1/memory/sync"+path, body, l.cookie, l.csrf))
		if rr.Code != want {
			t.Fatalf("%s %s: %d %s", method, path, rr.Code, rr.Body)
		}
		if out != nil {
			if err := json.Unmarshal(rr.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
	}
	a.write(t, "note", "from mac", "")
	time.Sleep(2 * time.Millisecond)
	b.write(t, "note", "from nix", "")
	a.rt.Memory.Pass(context.Background())
	var o sharedmemory.SyncOverview
	do(a, "GET", "", "", 200, &o)
	if !o.Enabled || o.Self.Name != "mac" || len(o.Devices) != 1 || !o.Devices[0].Online || len(o.Projects) != 1 {
		t.Fatalf("%+v", o)
	}
	if p := o.Projects[0]; !p.Sync || len(p.Conflicts) != 1 || p.Conflicts[0].Description != "About note" || p.Devices[0].State != "conflict" {
		t.Fatalf("%+v", p)
	}
	var c struct {
		Versions []sharedmemory.ConflictVersion
	}
	do(b, "GET", "/conflict?project=demo&id=note", "", 200, &c)
	if len(c.Versions) != 2 || !c.Versions[0].Current || c.Versions[0].Body != "from nix" || c.Versions[1].DeviceName != "mac" {
		t.Fatalf("%+v", c)
	}
	pick := func(keep string, seen ...string) string {
		raw, _ := json.Marshal(map[string]any{"project": "demo", "id": "note", "keep": keep, "seen": seen})
		return string(raw)
	}
	mac, nix := c.Versions[1].Revision, c.Versions[0].Revision
	do(b, "POST", "/resolve", pick(mac, mac), 409, nil)
	do(b, "POST", "/resolve", pick(mac, mac, nix), 200, nil)
	do(b, "GET", "/conflict?project=demo&id=note", "", 200, &c)
	if len(c.Versions) != 0 {
		t.Fatalf("%+v", c)
	}
	b.rt.Memory.Pass(context.Background())
	if data, err := os.ReadFile(filepath.Join(a.client.Home, "shared-memory", "demo", "note.md")); err != nil || !strings.Contains(string(data), "from mac") {
		t.Fatal(string(data), err)
	}

	do(a, "PUT", "", `{"project":"demo","sync":false}`, 200, &o)
	if o.Projects[0].Sync || !o.Enabled {
		t.Fatalf("%+v", o)
	}
	do(a, "PUT", "", `{"enabled":false}`, 200, &o)
	if o.Enabled {
		t.Fatalf("%+v", o)
	}
	do(a, "PUT", "", `{"sync":true}`, 400, nil)
	do(a, "PUT", "", `{}`, 400, nil)
	do(a, "PUT", "", `{"project":"other","sync":true}`, 404, nil)
	do(a, "GET", "/conflict?project=other&id=note", "", 404, nil)
	do(a, "POST", "/now", "", 202, nil)
}
