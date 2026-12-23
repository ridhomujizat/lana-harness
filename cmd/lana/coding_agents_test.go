package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ridhomujizat/lana-harness/internal/memoryagents"
)

func TestMemoryAgentsOfThisLaptop(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", filepath.Join(home, "bin"))
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	bin := filepath.Join(home, "store", "lana")
	link := filepath.Join(home, ".local", "bin", "lana")
	for _, dir := range []string{".claude", ".codex", ".gemini/antigravity-cli", "store", ".local/bin", ".lana"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(bin, nil, 0700); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(bin)
	if err != nil {
		t.Fatal(err)
	}
	if got := stableBinaryPath(real); got != real {
		t.Fatal(got)
	}
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	if got := stableBinaryPath(real); got != link {
		t.Fatal(got)
	}
	list := memoryAgents(filepath.Join(home, ".lana"), func() bool { return true })
	for _, a := range list() {
		if err := a.Install(link); err != nil {
			t.Fatal(a.Reader, err)
		}
	}
	for _, path := range []string{".claude/settings.json", ".claude.json", ".codex/hooks.json", ".codex/config.toml", ".gemini/config/hooks.json", ".gemini/config/mcp_config.json"} {
		if _, err := os.Stat(filepath.Join(home, path)); err != nil {
			t.Error(err)
		}
	}
	for _, a := range list() {
		if state, err := a.State(link); state != memoryagents.Installed || err != nil {
			t.Error(a.Reader, state, err)
		}
	}
	if state, _ := memoryAgents(filepath.Join(home, ".lana"), func() bool { return false })()[2].State(link); state != memoryagents.Absent {
		t.Error("agy without its binary", state)
	}
	if err := os.RemoveAll(filepath.Join(home, ".codex")); err != nil {
		t.Fatal(err)
	}
	if state, _ := list()[1].State(link); state != memoryagents.Absent {
		t.Error(state)
	}
}
