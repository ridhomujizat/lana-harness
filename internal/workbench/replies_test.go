//go:build darwin || linux

package workbench

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testDA1Reply = "\x1b[?62;4;9;22c"
	testDSRReply = "\x1b[0n"
)

func TestReplyGateFilterTable(t *testing.T) {
	const pgid = 100
	cases := []struct {
		name string
		ask  func(*replyGate)
		in   string
		want string
	}{
		{"open DA1 keeps reply", func(g *replyGate) { g.asked(replyDA1, pgid) }, testDA1Reply, testDA1Reply},
		{"no open DA1 drops reply", nil, testDA1Reply, ""},
		{"DA1 from another pgid is dropped", func(g *replyGate) { g.asked(replyDA1, pgid+1) }, testDA1Reply, ""},
		{"DA1 between text is kept", func(g *replyGate) { g.asked(replyDA1, pgid) }, "ab" + testDA1Reply + "cd", "ab" + testDA1Reply + "cd"},
		{"DA1 between text is dropped", nil, "ab" + testDA1Reply + "cd", "abcd"},
		{"cursor position report passes", func(g *replyGate) { g.asked(replyDA1, pgid) }, "\x1b[1;2R", "\x1b[1;2R"},
		{"arrow key passes", func(g *replyGate) { g.asked(replyDA1, pgid) }, "\x1b[A", "\x1b[A"},
		{"secondary DA passes", func(g *replyGate) { g.asked(replyDA1, pgid) }, "\x1b[>0;276;0c", "\x1b[>0;276;0c"},
		{"incomplete DA1 at the end passes", func(g *replyGate) { g.asked(replyDA1, pgid) }, "\x1b[?62;4", "\x1b[?62;4"},
		{"DA1 query passes", func(g *replyGate) { g.asked(replyDA1, pgid) }, "\x1b[?c", "\x1b[?c"},
		{"plain text passes", func(g *replyGate) { g.asked(replyDA1, pgid) }, "hello", "hello"},
		{"open DSR keeps reply", func(g *replyGate) { g.asked(replyDSR, pgid) }, testDSRReply, testDSRReply},
		{"no open DSR drops reply", nil, testDSRReply, ""},
		{"DA1 ask does not keep DSR reply", func(g *replyGate) { g.asked(replyDA1, pgid) }, testDSRReply, ""},
		{"DSR ask does not keep DA1 reply", func(g *replyGate) { g.asked(replyDSR, pgid) }, testDA1Reply, ""},
		{"DSR query ESC[5n is not a reply", func(g *replyGate) { g.asked(replyDSR, pgid) }, "\x1b[5n", "\x1b[5n"},
		{"one ask keeps first DA1 and drops duplicate", func(g *replyGate) { g.asked(replyDA1, pgid) }, "a" + testDA1Reply + "b" + testDA1Reply + "c", "a" + testDA1Reply + "bc"},
	}
	for _, c := range cases {
		var g replyGate
		if c.ask != nil {
			c.ask(&g)
		}
		in := []byte(c.in)
		got := g.filter(in, pgid)
		if string(got) != c.want {
			t.Errorf("%s: filter(%q) = %q, want %q", c.name, c.in, got, c.want)
			continue
		}
		if c.want == c.in && len(in) > 0 && &got[0] != &in[0] {
			t.Errorf("%s: filter allocated when nothing was dropped", c.name)
		}
	}
}

func TestReplyGateConsumesOneAskPerReply(t *testing.T) {
	var g replyGate
	g.asked(replyDA1, 100)
	g.asked(replyDA1, 100)
	if got := g.filter([]byte(testDA1Reply), 100); string(got) != testDA1Reply {
		t.Fatalf("first reply = %q, want kept", got)
	}
	if got := g.filter([]byte(testDA1Reply), 100); string(got) != testDA1Reply {
		t.Fatalf("second reply = %q, want kept", got)
	}
	if got := g.filter([]byte(testDA1Reply), 100); len(got) != 0 {
		t.Fatalf("third reply = %q, want dropped", got)
	}
}

func TestReplyGateDropsStaleAsks(t *testing.T) {
	var g replyGate
	g.asked(replyDA1, 200)
	if got := g.filter([]byte(testDA1Reply), 100); len(got) != 0 {
		t.Fatalf("reply from another pgid = %q, want dropped", got)
	}
	if len(g.open[replyDA1]) != 0 {
		t.Fatalf("queue after reply = %v, want stale ask removed", g.open[replyDA1])
	}

	g.asked(replyDA1, 200)
	g.asked(replyDA1, 100)
	if got := g.filter([]byte(testDA1Reply), 100); string(got) != testDA1Reply {
		t.Fatalf("reply after stale ask = %q, want kept", got)
	}
	if len(g.open[replyDA1]) != 0 {
		t.Fatalf("queue after reply = %v, want empty", g.open[replyDA1])
	}
}

func TestReplyGateQueueCap(t *testing.T) {
	var g replyGate
	for i := 1; i <= replyQueueMax+1; i++ {
		g.asked(replyDA1, i)
	}
	if len(g.open[replyDA1]) != replyQueueMax {
		t.Fatalf("queue length = %d, want %d", len(g.open[replyDA1]), replyQueueMax)
	}
	if got := g.filter([]byte(testDA1Reply), 2); string(got) != testDA1Reply {
		t.Fatalf("reply for pgid 2 = %q, want kept", got)
	}

	var oldest replyGate
	for i := 1; i <= replyQueueMax+1; i++ {
		oldest.asked(replyDA1, i)
	}
	if got := oldest.filter([]byte(testDA1Reply), 1); len(got) != 0 {
		t.Fatalf("reply for the dropped oldest pgid = %q, want dropped", got)
	}
}

func TestScreenReportsQueries(t *testing.T) {
	var counts [2]int
	sc := newScreen(80, 24, func(string) {}, func(string) {}, func(kind int) { counts[kind]++ })
	defer sc.close()

	sc.write([]byte("\x1b["))
	if counts[replyDA1] != 0 {
		t.Fatalf("split query reported early: %d", counts[replyDA1])
	}
	sc.write([]byte("c"))
	if counts[replyDA1] != 1 || counts[replyDSR] != 0 {
		t.Fatalf("after split ESC[c: %v, want one DA1", counts)
	}

	sc.write([]byte("\x1b[0c"))
	if counts[replyDA1] != 2 {
		t.Fatalf("after ESC[0c: %v, want two DA1", counts)
	}

	sc.write([]byte("\x1b[5n"))
	if counts[replyDSR] != 1 || counts[replyDA1] != 2 {
		t.Fatalf("after ESC[5n: %v, want one DSR", counts)
	}

	sc.write([]byte("\x1b[6n"))
	sc.write([]byte("\x1b[>c"))
	sc.write([]byte("\x1b[>0;276;0c"))
	if counts[replyDA1] != 2 || counts[replyDSR] != 1 {
		t.Fatalf("other queries reported: %v, want unchanged", counts)
	}
}

// waitReplyOutput polls the collected client output until want appears, or
// fails at the deadline.
func waitReplyOutput(t *testing.T, snapshot func() string, want string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		got := snapshot()
		if strings.Contains(got, want) {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %q; output:\n%q", want, got)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestAttachDropsLateDeviceAttributesReply reproduces a Codex pane's exit
// fence: the program asks DA1, a client answers it, then the program exits and
// the shell owns the tty. A second client answer must not be written to the
// shell, where it would be typed as garbage (or run as a command).
func TestAttachDropsLateDeviceAttributesReply(t *testing.T) {
	bin := t.TempDir()
	script := `#!/bin/sh
saved=$(stty -g)
stty raw -echo
printf '\033[c'
n=$(dd bs=1 count=13 2>/dev/null | wc -c | tr -d ' ')
stty "$saved"
if [ "$n" -eq 13 ]; then
	printf 'fake-codex-ready\n'
else
	printf 'fake-codex-short-%s\n' "$n"
fi
`
	if err := os.WriteFile(filepath.Join(bin, "fakecodex"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	ss, err := newSession(newID(), CreateOptions{
		Command: []string{"/bin/sh"},
		Dir:     t.TempDir(),
		Cols:    1000,
		Env:     []string{"PS1=$ ", "ENV="},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(ss.kill)

	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close() })
	go ss.attach(server, modeControl, 1000, 24, nil)

	var mu sync.Mutex
	var out bytes.Buffer
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := client.Read(buf)
			if n > 0 {
				mu.Lock()
				out.Write(buf[:n])
				mu.Unlock()
			}
			if err != nil {
				return
			}
		}
	}()
	snapshot := func() string {
		mu.Lock()
		defer mu.Unlock()
		return out.String()
	}
	send := func(b []byte) {
		t.Helper()
		if _, err := client.Write(b); err != nil {
			t.Fatalf("client write: %v", err)
		}
	}

	waitReplyOutput(t, snapshot, "$ ", 10*time.Second)
	send([]byte("fakecodex\r"))
	waitReplyOutput(t, snapshot, "\x1b[c", 10*time.Second)

	reply := []byte(testDA1Reply)
	send(reply)
	marker := "fake-codex-ready"
	waitReplyOutput(t, snapshot, marker, 10*time.Second)

	// Wait until the shell owns the pty again and has drawn its prompt.
	ss.mu.Lock()
	p := ss.p
	ss.mu.Unlock()
	shell := p.pid()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if pgid, ok := p.foregroundGroup(); ok && pgid == shell {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("shell did not regain the pty; output:\n%q", snapshot())
		}
		time.Sleep(2 * time.Millisecond)
	}
	deadline = time.Now().Add(10 * time.Second)
	for {
		got := snapshot()
		if i := strings.Index(got, marker); i >= 0 && strings.Contains(got[i+len(marker):], "$ ") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for the shell prompt after %q; output:\n%q", marker, got)
		}
		time.Sleep(2 * time.Millisecond)
	}

	// A late second answer, and then a typed command that must reach the shell
	// cleanly.
	send(reply)
	send([]byte("echo ok-\"\"done\r"))
	got := waitReplyOutput(t, snapshot, "ok-done", 10*time.Second)
	markerAt := strings.Index(got, marker)
	after := got[markerAt+len(marker):]
	if strings.Contains(after, "62;4;9;22c") {
		t.Fatalf("late DA1 answer reached the shell; output after the program exited:\n%q", after)
	}
}
