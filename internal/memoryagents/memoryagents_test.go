package memoryagents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func agents(t *testing.T) (string, map[string]Agent) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "v1", "lana")
	write(t, bin, "one")
	at := func(name string) string { return filepath.Join(dir, name) }
	return bin, map[string]Agent{
		"claude": {"claude", true, []string{at("claude/settings.json"), at("claude-work/settings.json")}, at(".claude.json")},
		"codex":  {"codex", true, []string{at("codex/hooks.json")}, at("codex/config.toml")},
		"agy":    {"agy", true, []string{at("agy/hooks.json")}, at("agy/mcp_config.json")},
	}
}

func state(t *testing.T, a Agent, bin, want string) {
	t.Helper()
	got, err := a.State(bin)
	if err != nil || got != want {
		t.Fatalf("%s: state %q %v, want %q", a.Reader, got, err, want)
	}
}

const (
	claudeSeed = `{
  "numStartups": 12,
  "mcpServers": {"other": {"type": "http", "url": "https://x.test/?a=1&b=2"}},
  "big": 12345678901234567890
}
`
	codexSeed = `# my settings
model = "gpt-6"

[mcp_servers.other] # keep
command = "other"
args = [
  "a",
]

# about the profile
[profiles.fast]
model = "gpt-6-luna"
`
)

func TestInstallUpdateRemove(t *testing.T) {
	bin, all := agents(t)
	write(t, all["claude"].MCP, claudeSeed)
	write(t, all["codex"].MCP, codexSeed)
	for _, a := range all {
		state(t, a, bin, None)
		if err := a.Install(bin); err != nil {
			t.Fatal(a.Reader, err)
		}
		state(t, a, bin, Installed)
		for _, path := range append(a.Hooks, a.MCP) {
			if text := read(t, path); !strings.Contains(text, bin) || !strings.Contains(text, a.Reader) {
				t.Fatal(path, text)
			}
		}

		// A second install changes no byte.
		before := read(t, a.MCP) + read(t, a.Hooks[0])
		if err := a.Install(bin); err != nil || read(t, a.MCP)+read(t, a.Hooks[0]) != before {
			t.Fatal(a.Reader, "not idempotent", err)
		}

		// An update of Lana to another path asks for a new install.
		next := filepath.Join(filepath.Dir(filepath.Dir(bin)), "v2", "lana")
		write(t, next, "two")
		state(t, a, next, Outdated)
		if err := a.Install(next); err != nil {
			t.Fatal(err)
		}
		state(t, a, next, Installed)
		if text := read(t, a.MCP) + read(t, a.Hooks[0]); strings.Contains(text, bin) {
			t.Fatal("the old path is still there", text)
		}

		// A path that links to this Lana is kept.
		link := filepath.Join(filepath.Dir(next), a.Reader+"-link")
		if err := os.Symlink(next, link); err != nil {
			t.Fatal(err)
		}
		state(t, a, link, Installed)
		if err := a.Install(link); err != nil || strings.Contains(read(t, a.MCP)+read(t, a.Hooks[0]), "-link") {
			t.Fatal("rewrote a path that works", err)
		}

		if err := a.Remove(); err != nil {
			t.Fatal(err)
		}
		state(t, a, next, None)
		if err := a.Remove(); err != nil {
			t.Fatal("remove twice", err)
		}
	}
	if got := read(t, all["claude"].MCP); !strings.Contains(got, "12345678901234567890") || !strings.Contains(got, "?a=1&b=2") || strings.Contains(got, "lana") {
		t.Fatal(got)
	}
	if got := read(t, all["codex"].MCP); got != codexSeed {
		t.Fatalf("%q", got)
	}
}

func TestInstallKeepsTheOwnersOptions(t *testing.T) {
	bin, all := agents(t)
	codex, agy := all["codex"], all["agy"]
	write(t, codex.MCP, codexSeed+`
[mcp_servers."lana-memory"]
command = "/old/lana"
args = ["memory", "mcp", "codex"]
startup_timeout_sec = 20
enabled = false

[mcp_servers.lana-memory.env]
LANA_HOME = "/home/x/.lana"

[mcp_servers.lana-memory.tools.shared_memory_read]
approval_mode = "approve"

# about the last table
[tui]
theme = "x"
`)
	write(t, agy.MCP, `{"mcpServers":{"lana-memory":{"command":"/old/lana","args":["memory","mcp","agy"],"disabled":true,"note":"mine"}}}`)
	for _, a := range []Agent{codex, agy} {
		state(t, a, bin, Outdated)
		if err := a.Install(bin); err != nil {
			t.Fatal(err)
		}
		state(t, a, bin, Installed)
	}
	text := read(t, codex.MCP)
	for _, want := range []string{"startup_timeout_sec = 20", "/home/x/.lana", "approval_mode", "# about the last table\n[tui]", "# my settings", "# about the profile\n[profiles.fast]"} {
		if !strings.Contains(text, want) {
			t.Fatalf("lost %q in %s", want, text)
		}
	}
	if strings.Contains(text, "enabled") || strings.Contains(text, "/old/lana") {
		t.Fatal(text)
	}
	if text := read(t, agy.MCP); !strings.Contains(text, "mine") || strings.Contains(text, "disabled") {
		t.Fatal(text)
	}
}

func TestMissingPartIsOutdated(t *testing.T) {
	bin, all := agents(t)
	for _, a := range all {
		if err := a.Install(bin); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(a.MCP); err != nil {
			t.Fatal(err)
		}
		state(t, a, bin, Outdated)
	}
	// A new account has no hook yet.
	a := all["claude"]
	if err := a.Install(bin); err != nil {
		t.Fatal(err)
	}
	a.Hooks = append(a.Hooks, filepath.Join(t.TempDir(), "settings.json"))
	state(t, a, bin, Outdated)
}

func TestBrokenFilesAreLeftAlone(t *testing.T) {
	bin, all := agents(t)
	for reader, text := range map[string]string{"claude": `{"secret-value"`, "agy": `[]`, "codex": "x = = secret-value"} {
		a := all[reader]
		write(t, a.MCP, text)
		if _, err := a.State(bin); err == nil {
			t.Fatal(reader, "no error for a broken file")
		}
		err := a.Install(bin)
		if err == nil || strings.Contains(err.Error(), "secret-value") || read(t, a.MCP) != text {
			t.Fatal(reader, err)
		}
	}
	a := all["codex"]
	inline := `mcp_servers = { lana-memory = { command = "/old/lana" }, other = { command = "x" } }` + "\n"
	write(t, a.MCP, inline)
	if err := a.Install(bin); err == nil || read(t, a.MCP) != inline {
		t.Fatal("rewrote an inline table", err)
	}
	a.Found = false
	state(t, a, bin, Absent)
	if err := a.Install(bin); err == nil {
		t.Fatal("installed into an agent that is not here")
	}
}

func TestInstallWritesThroughLinks(t *testing.T) {
	bin, all := agents(t)
	for _, a := range all {
		target := filepath.Join(t.TempDir(), "real")
		write(t, target, "")
		if err := os.MkdirAll(filepath.Dir(a.MCP), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, a.MCP); err != nil {
			t.Fatal(err)
		}
		if err := a.Install(bin); err != nil {
			t.Fatal(a.Reader, err)
		}
		if info, err := os.Lstat(a.MCP); err != nil || info.Mode()&os.ModeSymlink == 0 || !strings.Contains(read(t, target), bin) {
			t.Fatal(a.Reader, "the link is gone", err)
		}
	}
}
