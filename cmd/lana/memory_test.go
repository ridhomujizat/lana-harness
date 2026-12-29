package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/sharedmemory"
)

// Exercise cmdRun all the way to the outgoing model request. A library
// session would omit both the recalled context and the two tools.
func TestRunSharedMemory(t *testing.T) {
	home, ws := t.TempDir(), t.TempDir()
	t.Setenv("LANA_HOME", home)
	var saw atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if skipModelList(w, r) {
			return
		}
		body, _ := io.ReadAll(r.Body)
		s := string(body)
		if strings.Contains(s, "test-marker-951") && strings.Contains(s, "shared_memory_read") && strings.Contains(s, "shared_memory_write") {
			saw.Store(true)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer server.Close()
	cfg := fmt.Sprintf(`[providers.local]
kind = "openai_compat"
base_url = %q
[agents.helper]
provider = "local"
model = "m"
workspace = %q
toolset = "custom"
tools = []
defer_tools = false
memory_capture = false
`, server.URL, ws)
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	readers := []string{"lana:helper"}
	if err := sharedmemory.Bind(home, ws, sharedmemory.Project{ID: "demo", Readers: readers, Writers: readers}); err != nil {
		t.Fatal(err)
	}
	c := sharedmemory.Client{Home: home, Workspace: ws, Reader: sharedmemory.Owner}
	if _, err := c.Write(sharedmemory.WriteInput{ID: "tunjung", Description: "test-marker-951"}); err != nil {
		t.Fatal(err)
	}
	out, code := captureStdout(t, func() int { return cmdRun([]string{"--agent", "helper", "--output", "json", "Tunjung"}) })
	if code != 0 || !saw.Load() {
		t.Fatalf("shared context or tools missing, exit %d, output %s", code, out)
	}
}

func TestMemoryHook(t *testing.T) {
	home, dir, ws := t.TempDir(), t.TempDir(), t.TempDir()
	config := fmt.Sprintf(`[{"workspaces":[%q],"directory":%q,"readers":["claude","codex","agy"]}]`, ws, dir)
	if err := os.WriteFile(filepath.Join(home, "shared-memory.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "graph.md"), []byte("---\ndescription: Use Pele\n---\nprivate"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ reader, input, key string }{
		{"claude", `{"cwd":%q,"hook_event_name":"UserPromptSubmit","prompt":"graph"}`, "additionalContext"},
		{"codex", `{"cwd":%q,"hook_event_name":"UserPromptSubmit","prompt":"graph"}`, "additionalContext"},
		{"agy", `{"cwd":%q,"hookEventName":"PreInvocation","invocationNum":0,"lastUserInput":"graph"}`, "injectSteps"},
		{"agy", `{"cwd":%q,"hookEventName":"PreInvocation","invocationNum":1,"lastUserInput":"graph"}`, ""},
		{"agy", `{"cwd":%q,"hookEventName":"PreInvocation","invocationNum":0,"workspacePaths":["a","b"],"lastUserInput":"graph"}`, ""},
		{"codex", `{"cwd":%q,"hook_event_name":"SessionStart","prompt":"graph"}`, ""},
		{"claude", `{"cwd":%q,`, ""},
	} {
		got, err := json.Marshal(memoryHook(strings.NewReader(fmt.Sprintf(tc.input, ws)), home, tc.reader))
		if err != nil {
			t.Fatal(err)
		}
		text := string(got)
		if tc.key == "" {
			if text != "{}" {
				t.Error(text)
			}
		} else if !strings.Contains(text, tc.key) || !strings.Contains(text, "Use Pele") || strings.Contains(text, "private") {
			t.Error(text)
		}
	}
}

func memoryBind(t *testing.T, p sharedmemory.Project) (string, sharedmemory.Client) {
	t.Helper()
	home, ws := t.TempDir(), t.TempDir()
	t.Setenv("LANA_HOME", home)
	if p.ID == "" {
		p.ID = "testing"
	}
	if len(p.Readers) == 0 {
		p.Readers = []string{"claude", "codex", "agy"}
	}
	if len(p.Writers) == 0 {
		p.Writers = []string{"claude", "codex"}
	}
	if err := sharedmemory.Bind(home, ws, p); err != nil {
		t.Fatal(err)
	}
	return home, sharedmemory.Client{Home: home, Workspace: ws, Reader: sharedmemory.Owner}
}

func writeMemorySource(t *testing.T, dir, name, data string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func memorySilenceStderr(t *testing.T) {
	t.Helper()
	old := os.Stderr
	devnull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	os.Stderr = devnull
	t.Cleanup(func() {
		os.Stderr = old
		_ = devnull.Close()
	})
}

func TestMemoryMCPClients(t *testing.T) {
	for _, name := range []string{"claude", "codex", "agy", "cmd", "omp", "cursor", "dsh"} {
		if !memoryMCPClientName(name) {
			t.Errorf("mcp gate rejected %q", name)
		}
	}
	for _, name := range []string{"", "other", "claude-code"} {
		if memoryMCPClientName(name) {
			t.Errorf("mcp gate accepted %q", name)
		}
	}
	if err := memoryCommand(sharedmemory.Client{}, []string{"mcp", "other"}); err == nil {
		t.Fatal("unknown mcp client accepted")
	}
}

func TestMemoryHookClients(t *testing.T) {
	memorySilenceStderr(t)
	home := t.TempDir()
	t.Setenv("LANA_HOME", home)
	for _, name := range []string{"cmd", "omp", "cursor", "dsh"} {
		if memoryClientName(name) {
			t.Errorf("hook gate accepted %q", name)
		}
		c := sharedmemory.Client{Home: home, Workspace: home, Reader: sharedmemory.Owner}
		if err := memoryCommand(c, []string{"hooks", "install", name}); err == nil {
			t.Errorf("hooks accepted %q", name)
		}
		if code := cmdMemory([]string{"hook", name}); code == 0 {
			t.Errorf("hook accepted %q", name)
		}
	}
}

func TestMemoryStatus(t *testing.T) {
	_, c := memoryBind(t, sharedmemory.Project{Subfolders: true})
	out, _ := captureStdout(t, func() int {
		if err := memoryCommand(c, []string{"status"}); err != nil {
			t.Error(err)
			return 1
		}
		return 0
	})
	if !strings.Contains(out, "Git worktrees  false\nSubfolders  true\nImport folders  none\n") {
		t.Fatalf("status output %q", out)
	}
	dir := t.TempDir()
	writeMemorySource(t, dir, "a.md", "---\ndescription: Use branches\n---\nbody")
	if err := sharedmemory.AddImport(c.Home, c.Workspace, dir); err != nil {
		t.Fatal(err)
	}
	out, _ = captureStdout(t, func() int {
		if err := memoryCommand(c, []string{"status"}); err != nil {
			t.Error(err)
			return 1
		}
		return 0
	})
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Subfolders  true\nImport folders  "+resolved+"\n") {
		t.Fatalf("status output %q", out)
	}
}

func TestMemoryImportKeep(t *testing.T) {
	_, c := memoryBind(t, sharedmemory.Project{})
	dir := t.TempDir()
	writeMemorySource(t, dir, "a.md", "---\ndescription: Use branches\n---\nbody")
	want := []string{
		"Imported 1, skipped 0 duplicates, 0 invalid, 0 sensitive\n",
		"Imported 0, skipped 1 duplicates, 0 invalid, 0 sensitive\n",
	}
	for i, line := range want {
		out, code := captureStdout(t, func() int {
			if err := memoryCommand(c, []string{"import", "--keep", dir}); err != nil {
				t.Error(err)
				return 1
			}
			return 0
		})
		if code != 0 || out != line {
			t.Fatalf("import %d output %q, code %d", i, out, code)
		}
	}
	p, err := c.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Imports) != 1 || p.Imports[0] != resolved {
		t.Fatal(p.Imports, resolved)
	}
}

func TestMemorySyncCommand(t *testing.T) {
	src := t.TempDir()
	writeMemorySource(t, src, "a.md", "---\ndescription: Use branches\n---\nbody")
	_, c := memoryBind(t, sharedmemory.Project{Imports: []string{src}})
	out, code := captureStdout(t, func() int {
		if err := memoryCommand(c, []string{"sync"}); err != nil {
			t.Error(err)
			return 1
		}
		return 0
	})
	want := "Synced: imported 1, updated 0, unchanged 0, kept 0, invalid 0, sensitive 0\n"
	if code != 0 || out != want {
		t.Fatalf("sync output %q, code %d", out, code)
	}
}

func TestMemorySyncLoop(t *testing.T) {
	oldFirst, oldEvery := memorySyncFirst, memorySyncEvery
	memorySyncFirst, memorySyncEvery = 10*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() {
		memorySyncFirst, memorySyncEvery = oldFirst, oldEvery
	})
	oldLog := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	t.Cleanup(func() { slog.SetDefault(oldLog) })
	src := t.TempDir()
	home, _ := memoryBind(t, sharedmemory.Project{Imports: []string{src}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		runMemorySync(ctx, home)
		close(done)
	}()
	writeMemorySource(t, src, "a.md", "---\ndescription: Use branches\n---\nbody")
	deadline := time.Now().Add(5 * time.Second)
	imported := false
	for time.Now().Before(deadline) {
		if _, err := os.Stat(filepath.Join(home, "shared-memory", "testing", "a.md")); err == nil {
			imported = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("sync loop did not stop after cancel")
	}
	if !imported {
		t.Fatal("sync loop did not import the note")
	}
}

func TestMemorySyncLoopCancelled(t *testing.T) {
	home := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		runMemorySync(ctx, home)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runMemorySync did not return after cancel")
	}
}

func TestMemorySyncCommands(t *testing.T) {
	home, c := memoryBind(t, sharedmemory.Project{})
	t.Chdir(c.Workspace)
	memorySilenceStderr(t)
	run := func(want int, args ...string) string {
		t.Helper()
		out, code := captureStdout(t, func() int { return cmdMemory(args) })
		if code != want {
			t.Fatalf("%v: exit %d, output %s", args, code, out)
		}
		return out
	}
	if out := run(0, "status"); strings.Contains(out, "Sync  ") {
		t.Fatal("no linked laptop, no sync line", out)
	}
	nix := sharedmemory.Device{ID: "d_nix", Name: "nix"}
	service := sharedmemory.NewSyncService(home, func() sharedmemory.Device { return sharedmemory.Device{ID: "d_mac", Name: "mac"} },
		func() []sharedmemory.Device { return []sharedmemory.Device{nix} }, nil)
	body := "from mac"
	if _, err := c.Write(sharedmemory.WriteInput{ID: "note", Description: "Note", Body: &body}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Check(nix, sharedmemory.CheckRequest{Protocol: sharedmemory.SyncProtocol, Projects: map[string]string{"testing": ""}}); err != nil {
		t.Fatal(err)
	}
	if out := run(0, "status"); !strings.Contains(out, "Sync  nix: pending") || !strings.Contains(out, "1 change") {
		t.Fatal(out)
	}
	run(0, "sync", "off")
	if out := run(0, "status"); !strings.Contains(out, "Sync is off on this laptop") {
		t.Fatal(out)
	}
	run(0, "sync", "on")
	run(0, "sync", "off", "--all")
	run(0, "sync", "on", "--all")
	run(1, "sync", "maybe")

	text := "---\ndescription: Note\n---\n\nfrom nix"
	item := fmt.Sprintf(`{"protocol":1,"project":"testing","items":[{"id":"note","versions":[{"clock":{"n":1},"change":"n:1","revision":%q,"device":"d_nix","device_name":"nix","time":"2026-01-01T00:00:00Z","content":%q}]}]}`,
		fmt.Sprintf("%x", sha256.Sum256([]byte(text)))[:24], text)
	var in sharedmemory.ExchangeRequest
	if err := json.Unmarshal([]byte(item), &in); err != nil {
		t.Fatal(err)
	}
	if resp, err := service.Exchange(nix, in); err != nil || len(resp.Refused) != 0 {
		t.Fatal(resp, err)
	}
	out := run(0, "conflicts")
	if !strings.Contains(out, "nix") || !strings.Contains(out, "mac") || !strings.Contains(out, "(in use)") {
		t.Fatal(out)
	}
	run(1, "resolve", "note", "wrong")
	run(0, "resolve", "note", in.Items[0].Versions[0].Revision)
	if out := run(0, "read", "note"); !strings.Contains(out, "from nix") {
		t.Fatal(out)
	}
	if out := run(0, "conflicts"); !strings.Contains(out, "No conflicts") {
		t.Fatal(out)
	}
	run(1, "resolve", "note", "wrong")
}

// The prompt of a project task already has the notes that fit it, so its hook
// gives only the preferences of the owner.
func TestMemoryHookOfAProjectTask(t *testing.T) {
	t.Setenv("LANA_MEMORY_RECALL", "off")
	home, dir, ws := t.TempDir(), t.TempDir(), t.TempDir()
	for path, text := range map[string]string{
		filepath.Join(home, "shared-memory.json"):              fmt.Sprintf(`[{"workspaces":[%q],"directory":%q,"readers":["claude"]}]`, ws, dir),
		filepath.Join(dir, "graph.md"):                         "---\ndescription: Use Pele\n---\nprivate",
		filepath.Join(home, "shared-memory", "preferences.md"): "Answer briefly",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for cwd, want := range map[string]bool{ws: true, t.TempDir(): false} {
		got, err := json.Marshal(memoryHook(strings.NewReader(fmt.Sprintf(`{"cwd":%q,"hook_event_name":"UserPromptSubmit","prompt":"graph"}`, cwd)), home, "claude"))
		if err != nil {
			t.Fatal(err)
		}
		if text := string(got); strings.Contains(text, "Pele") || strings.Contains(text, "Answer briefly") != want {
			t.Errorf("bound %v: %s", want, text)
		}
	}
}
