package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/ridhomujizat/lana-harness/config"
	"github.com/ridhomujizat/lana-harness/core"
)

// TestWorkbenchSettingsView covers API-WBA-001: the daemon's GET /v1/config
// settings return the same workbench object the API saved, with the defaults.
func TestWorkbenchSettingsView(t *testing.T) {
	home := t.TempDir()
	folder := t.TempDir()
	raw := "[agents.coder]\nmodel = \"m\"\n\n[agents.plain]\nmodel = \"m\"\n\n[agents.coder.workbench]\nenabled = true\nmax_agents = 4\nanswers = \"full_auto\"\nfolders = [\"" + folder + "\"]\n\n[[agents.coder.workbench.agents]]\nid = \"claude-code\"\naccount = \"main\"\nmodel = \"opus\"\npermission = \"bypass\"\n"
	if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := config.Load(context.Background(), config.Options{Home: home})
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	settings := settingsFromConfig(result.Config)
	got := settings.Agents["coder"].Workbench
	want := core.WorkbenchConfig{
		Enabled:   true,
		MaxAgents: 4,
		Answers:   "full_auto",
		Folders:   []string{folder},
		Agents: []core.WorkbenchAgentConfig{
			{ID: "claude-code", Account: "main", Model: "opus", Permission: "bypass"},
		},
	}
	if got == nil || !reflect.DeepEqual(*got, want) {
		t.Fatalf("coder workbench = %+v, want %+v", got, want)
	}
	plain := settings.Agents["plain"].Workbench
	def := core.DefaultWorkbenchConfig()
	if plain == nil || plain.Enabled != def.Enabled || plain.MaxAgents != def.MaxAgents ||
		plain.Answers != def.Answers || plain.Folders == nil || len(plain.Folders) != 0 ||
		plain.Agents == nil || len(plain.Agents) != 0 {
		t.Fatalf("plain workbench = %+v, want defaults %+v", plain, def)
	}
}
