package workbench

import (
	"context"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readUntilCount reads until want has appeared n times, or fails at the
// deadline.
func readUntilCount(t *testing.T, r io.Reader, want string, n int, timeout time.Duration) string {
	t.Helper()
	conn, ok := r.(net.Conn)
	if !ok {
		t.Fatal("stream is not a net.Conn")
	}
	deadline := time.Now().Add(timeout)
	var got strings.Builder
	buf := make([]byte, 4096)
	for strings.Count(got.String(), want) < n {
		if err := conn.SetReadDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		c, err := conn.Read(buf)
		if c > 0 {
			got.Write(buf[:c])
		}
		if err != nil {
			if strings.Count(got.String(), want) >= n {
				return got.String()
			}
			t.Fatalf("reading %d copies of %q: %v (got %q)", n, want, err, got.String())
		}
	}
	return got.String()
}

// writeRestoreMode writes the restore mode file for home (spec 89 REQ-WLR-001).
func writeRestoreMode(t *testing.T, home, mode string) {
	t.Helper()
	writeTestFile(t, RestoreModePath(home), `{"agents":"`+mode+`"}`)
}

func TestReadRestoreMode(t *testing.T) {
	home := shortHome(t)
	if got := readRestoreMode(home); got != RestoreOpen {
		t.Fatalf("missing restore.json = %q, want %q", got, RestoreOpen)
	}
	cases := []struct {
		name string
		body string
		want string
	}{
		{"open", `{"agents":"open"}`, RestoreOpen},
		{"startup", `{"agents":"startup"}`, RestoreStartup},
		{"off", `{"agents":"off"}`, RestoreOff},
		{"unknown value", `{"agents":"later"}`, RestoreOpen},
		{"bad json", `{`, RestoreOpen},
	}
	for _, c := range cases {
		writeTestFile(t, RestoreModePath(home), c.body)
		if got := readRestoreMode(home); got != c.want {
			t.Errorf("%s: readRestoreMode = %q, want %q", c.name, got, c.want)
		}
	}
	for _, m := range []string{RestoreOpen, RestoreStartup, RestoreOff} {
		if !ValidRestoreMode(m) {
			t.Errorf("ValidRestoreMode(%q) = false, want true", m)
		}
	}
	for _, m := range []string{"", "later", "OPEN"} {
		if ValidRestoreMode(m) {
			t.Errorf("ValidRestoreMode(%q) = true, want false", m)
		}
	}
}

// setupRestoreAgent writes one restored claude session record for home in mode
// and uses catScript as the login shell, so whatever is typed into the pane
// echoes back. It returns home, the session id and the expected resume line.
func setupRestoreAgent(t *testing.T, mode string) (home, id, line string) {
	t.Helper()
	home = shortHome(t)
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	dir := t.TempDir()
	t.Setenv("SHELL", catScript(t))
	const uuid = "0123abcd-0000-0000-0000-000000000000"
	writeClaudeTranscript(t, filepath.Join(userHome, ".claude"), uuid)
	if mode != "" {
		writeRestoreMode(t, home, mode)
	}
	id = "dddddddddddd"
	now := time.Now()
	rec := sessionRecord{
		ID: id, Title: "one", Command: []string{"claude"}, Dir: dir,
		Created: now, Cols: 80, Rows: 24, LastDir: dir,
		Agent: "claude", AgentSession: uuid, AgentCwd: dir, AgentSeen: now,
	}
	if err := writeRecords(home, []sessionRecord{rec}); err != nil {
		t.Fatal(err)
	}
	return home, id, "claude --resume " + uuid
}

// Spec 89 REQ-WLR-001, REQ-WLR-004, REQ-WLR-005: in mode open the restored
// pane reports resume_pending, types nothing until its first attach, and the
// first attach runs the resume exactly once.
func TestRestoreAgentModeOpenIsLazy(t *testing.T) {
	home, id, line := setupRestoreAgent(t, RestoreOpen)
	serveCore(t, home)
	c := mustClient(t, home)
	ctx := context.Background()

	g, err := c.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !g.ResumePending || g.ResumedAgent != "claude" {
		t.Fatalf("mode open session = %+v, want resume_pending and resumed_agent claude", g)
	}

	// Nothing was typed at restore: after the startup delay has passed, the
	// replay holds no resume line.
	time.Sleep(resumeDelay + 200*time.Millisecond)
	stream, err := c.Attach(ctx, id, "view")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	replay := readReplay(t, stream)
	if strings.Contains(string(replay), line) {
		t.Fatalf("mode open typed before attach: replay = %q", replay)
	}

	// The first attach runs the pending resume. The typed line is echoed twice
	// (the tty echo and cat), so wait for both echoes before attaching again.
	if got := readUntilCount(t, stream, line, 2, 5*time.Second); strings.Count(got, line) < 2 {
		t.Fatalf("first attach replay = %q, want 2 copies of %q", got, line)
	}
	waitFor(t, "resume pending cleared", func() bool {
		g, err := c.Get(ctx, id)
		return err == nil && !g.ResumePending
	})

	// The second attach types nothing more: the first typed line is echoed
	// twice (the tty echo and cat), and nothing arrives after the replay.
	stream2, err := c.Attach(ctx, id, "view")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream2.Close() }()
	replay2 := readReplay(t, stream2)
	if got := strings.Count(string(replay2), line); got != 2 {
		t.Fatalf("second attach replay has %d copies of the line, want 2: %q", got, replay2)
	}
	conn, ok := stream2.(net.Conn)
	if !ok {
		t.Fatal("attach stream is not a net.Conn")
	}
	if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1024)
	if n, err := conn.Read(buf); n > 0 {
		t.Fatalf("second attach typed again: %q (%v)", buf[:n], err)
	}
}

// Spec 89 REQ-WLR-001: in mode startup the resume line is typed at restore,
// without any attach.
func TestRestoreAgentModeStartupTypesAtRestore(t *testing.T) {
	home, id, line := setupRestoreAgent(t, RestoreStartup)
	serveCore(t, home)
	c := mustClient(t, home)
	ctx := context.Background()

	g, err := c.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if g.ResumePending || g.ResumedAgent != "claude" {
		t.Fatalf("mode startup session = %+v, want resumed_agent claude and no resume_pending", g)
	}

	// The line is typed without an attach, so it is already in the replay.
	time.Sleep(resumeDelay + 200*time.Millisecond)
	stream, err := c.Attach(ctx, id, "view")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	replay := readReplay(t, stream)
	if !strings.Contains(string(replay), line) {
		t.Fatalf("mode startup replay = %q, want %q typed at restore", replay, line)
	}
}

// Spec 89 REQ-WLR-001: in mode off nothing is typed and resumed_agent is not
// set.
func TestRestoreAgentModeOffTypesNothing(t *testing.T) {
	home, id, line := setupRestoreAgent(t, RestoreOff)
	serveCore(t, home)
	c := mustClient(t, home)
	ctx := context.Background()

	g, err := c.Get(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if g.ResumePending || g.ResumedAgent != "" {
		t.Fatalf("mode off session = %+v, want no resume_pending and no resumed_agent", g)
	}

	stream, err := c.Attach(ctx, id, "view")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	replay := readReplay(t, stream)
	if strings.Contains(string(replay), line) {
		t.Fatalf("mode off replay = %q, want no resume line", replay)
	}
	conn, ok := stream.(net.Conn)
	if !ok {
		t.Fatal("attach stream is not a net.Conn")
	}
	if err := conn.SetReadDeadline(time.Now().Add(resumeDelay + 300*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4096)
	if n, err := conn.Read(buf); n > 0 {
		t.Fatalf("mode off typed %q (%v)", buf[:n], err)
	} else if ne, ok := err.(net.Error); !ok || !ne.Timeout() {
		t.Fatalf("mode off read = %v, want a timeout with no output", err)
	}
}

// Spec 89 REQ-WLR-003: a pending resume keeps the persisted agent fields from
// expiring, however old the last agent sighting is.
func TestPendingResumeBlocksAgentExpiry(t *testing.T) {
	stale := &session{
		rAgent: "claude", agentSession: "id", agentCwd: "/tmp",
		agentConfigDir: "/cfg", agentSeen: time.Now().Add(-11 * time.Minute),
		agentPID:      42,
		pendingLine:   "claude --resume id",
		pendingResume: func() {},
	}
	stale.mu.Lock()
	stale.expireAgentLocked(time.Now())
	stale.mu.Unlock()
	if stale.rAgent != "claude" || stale.agentSession != "id" || stale.agentCwd != "/tmp" ||
		stale.agentConfigDir != "/cfg" || stale.agentSeen.IsZero() {
		t.Fatalf("pending session lost agent fields: %+v", stale)
	}
	// Once no resume is pending, the stale fields expire as before.
	stale.mu.Lock()
	stale.clearPendingResumeLocked()
	stale.expireAgentLocked(time.Now())
	stale.mu.Unlock()
	if stale.rAgent != "" || stale.agentSession != "" || stale.agentCwd != "" ||
		stale.agentConfigDir != "" || !stale.agentSeen.IsZero() {
		t.Fatalf("non-pending stale session kept agent fields: %+v", stale)
	}
}

// Spec 89 REQ-WLR-004: a restart drops a pending resume.
func TestRestartClearsPendingResume(t *testing.T) {
	ss, err := newSession(newID(), CreateOptions{
		Command: []string{catScript(t)}, Dir: t.TempDir(), Cols: 80, Rows: 24,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.kill()
	ss.mu.Lock()
	ss.pendingLine = "claude --resume id"
	ss.pendingResume = func() {}
	ss.restored, ss.resumedAgent = time.Now(), "claude"
	ss.mu.Unlock()

	if err := ss.restart(); err != nil {
		t.Fatal(err)
	}
	ss.mu.Lock()
	pending := ss.pendingLine != "" || ss.pendingResume != nil
	restored, agent := ss.restored, ss.resumedAgent
	ss.mu.Unlock()
	if pending || !restored.IsZero() || agent != "" {
		t.Fatalf("restart kept pending=%v restored=%v agent=%q", pending, restored, agent)
	}
}
