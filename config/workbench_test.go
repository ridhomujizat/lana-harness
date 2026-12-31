package config

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

// TestWorkbenchConfigDefaults covers API-WBA-001, REQ-WBA-002: a loaded agent
// without [agents.<name>.workbench] gets the defaults off, 3 at once, light
// answers and no folders or coding agents.
func TestWorkbenchConfigDefaults(t *testing.T) {
	res, err := loadAgentKeys(t, "[agents.coder]\nmodel = \"m\"\n")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	wb := res.Config.Agents["coder"].Workbench
	if wb == nil {
		t.Fatal("Workbench is nil for an agent without the table")
	}
	if wb.Enabled || wb.MaxAgents != 3 || wb.Answers != "light" {
		t.Fatalf("defaults = %+v", *wb)
	}
	if wb.Folders == nil || len(wb.Folders) != 0 || wb.Agents == nil || len(wb.Agents) != 0 {
		t.Fatalf("default lists = folders %#v agents %#v", wb.Folders, wb.Agents)
	}

	// A partial table fills only the missing defaults.
	res, err = loadAgentKeys(t, "[agents.coder]\nmodel = \"m\"\n\n[agents.coder.workbench]\nenabled = true\n")
	if err != nil {
		t.Fatalf("Load partial: %v", err)
	}
	wb = res.Config.Agents["coder"].Workbench
	if wb == nil || !wb.Enabled || wb.MaxAgents != 3 || wb.Answers != "light" {
		t.Fatalf("partial defaults = %+v", wb)
	}
	if wb.Folders == nil || wb.Agents == nil {
		t.Fatalf("partial default lists = folders %#v agents %#v", wb.Folders, wb.Agents)
	}
}

// TestWorkbenchConfigDecodesFields covers the table shape of API-WBA-001.
func TestWorkbenchConfigDecodesFields(t *testing.T) {
	const table = `[agents.coder]
model = "m"

[agents.coder.workbench]
enabled = true
max_agents = 5
answers = "full_auto"
folders = ["/tmp"]

[[agents.coder.workbench.agents]]
id = "claude-code"
account = "main"
model = "opus"
permission = "bypass"

[[agents.coder.workbench.agents]]
id = "omp"
account = "work"
model = "sonnet"
permission = "yolo"
`
	res, err := loadAgentKeys(t, table)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	wb := res.Config.Agents["coder"].Workbench
	want := core.WorkbenchConfig{
		Enabled:   true,
		MaxAgents: 5,
		Answers:   "full_auto",
		Folders:   []string{"/tmp"},
		Agents: []core.WorkbenchAgentConfig{
			{ID: "claude-code", Account: "main", Model: "opus", Permission: "bypass"},
			{ID: "omp", Account: "work", Model: "sonnet", Permission: "yolo"},
		},
	}
	if wb == nil || !reflect.DeepEqual(*wb, want) {
		t.Fatalf("workbench = %+v, want %+v", wb, want)
	}
}

// TestNeverAskNeedsFullAuto covers API-WBA-001, AC-WBA-002: a permission mode
// that never asks is refused unless answers = "full_auto".
func TestNeverAskNeedsFullAuto(t *testing.T) {
	cases := []struct {
		agent      string
		permission string
	}{
		{"claude-code", "auto"},
		{"claude-code", "bypass"},
		{"codex", "workspace-never"},
		{"codex", "bypass"},
		{"antigravity", "auto"},
		{"antigravity", "bypass"},
		{"command-code", "dont-ask"},
		{"command-code", "yolo"},
		{"omp", "yolo"},
	}
	for _, tc := range cases {
		t.Run(tc.agent+" "+tc.permission, func(t *testing.T) {
			table := `[agents.coder]
model = "m"

[agents.coder.workbench]
answers = "light"

[[agents.coder.workbench.agents]]
id = "` + tc.agent + `"
permission = "` + tc.permission + `"
`
			errs := agentKeyErrors(t, table)
			found := findError(errs, "agents.coder.workbench.agents.0.permission")
			if found == nil || !strings.Contains(found.Msg, "full_auto") {
				t.Fatalf("errors = %v, want permission full_auto error", errs)
			}

			// The same table with default answers (light) is refused too.
			defaultTable := strings.Replace(table, "answers = \"light\"\n", "", 1)
			errs = agentKeyErrors(t, defaultTable)
			if found := findError(errs, "agents.coder.workbench.agents.0.permission"); found == nil {
				t.Fatalf("default answers errors = %v", errs)
			}

			// With full_auto the same never-ask mode passes.
			fullAuto := strings.Replace(table, `answers = "light"`, `answers = "full_auto"`, 1)
			if _, err := loadAgentKeys(t, fullAuto); err != nil {
				t.Fatalf("full auto load: %v", err)
			}
		})
	}
}

// TestWorkbenchConfigValidation covers the API-WBA-001 constraints with their
// field paths.
func TestWorkbenchConfigValidation(t *testing.T) {
	cases := []struct {
		name  string
		table string
		key   string
		msg   string
	}{
		{
			name:  "max agents too low",
			table: "[agents.coder]\nmodel = \"m\"\n[agents.coder.workbench]\nmax_agents = 0\n",
			key:   "agents.coder.workbench.max_agents",
			msg:   "between 1 and 10",
		},
		{
			name:  "max agents too high",
			table: "[agents.coder]\nmodel = \"m\"\n[agents.coder.workbench]\nmax_agents = 11\n",
			key:   "agents.coder.workbench.max_agents",
			msg:   "between 1 and 10",
		},
		{
			name:  "answers invalid",
			table: "[agents.coder]\nmodel = \"m\"\n[agents.coder.workbench]\nanswers = \"sometimes\"\n",
			key:   "agents.coder.workbench.answers",
			msg:   "light",
		},
		{
			name:  "folder relative",
			table: "[agents.coder]\nmodel = \"m\"\n[agents.coder.workbench]\nfolders = [\"relative/project\"]\n",
			key:   "agents.coder.workbench.folders.0",
			msg:   "absolute",
		},
		{
			name:  "folder root",
			table: "[agents.coder]\nmodel = \"m\"\n[agents.coder.workbench]\nfolders = [\"/\"]\n",
			key:   "agents.coder.workbench.folders.0",
			msg:   "root",
		},
		{
			name:  "unknown coding agent",
			table: "[agents.coder]\nmodel = \"m\"\n[[agents.coder.workbench.agents]]\nid = \"nope\"\n",
			key:   "agents.coder.workbench.agents.0.id",
			msg:   "unknown coding agent",
		},
		{
			name:  "duplicate coding agent",
			table: "[agents.coder]\nmodel = \"m\"\n[[agents.coder.workbench.agents]]\nid = \"claude-code\"\n[[agents.coder.workbench.agents]]\nid = \"claude-code\"\n",
			key:   "agents.coder.workbench.agents.1.id",
			msg:   "listed twice",
		},
		{
			name:  "command-code account fixed",
			table: "[agents.coder]\nmodel = \"m\"\n[[agents.coder.workbench.agents]]\nid = \"command-code\"\naccount = \"main\"\n",
			key:   "agents.coder.workbench.agents.0.account",
			msg:   `must be ""`,
		},
		{
			name:  "dsh account fixed",
			table: "[agents.coder]\nmodel = \"m\"\n[[agents.coder.workbench.agents]]\nid = \"dsh\"\naccount = \"main\"\n",
			key:   "agents.coder.workbench.agents.0.account",
			msg:   `must be ""`,
		},
		{
			name:  "permission not for tool",
			table: "[agents.coder]\nmodel = \"m\"\n[[agents.coder.workbench.agents]]\nid = \"claude-code\"\npermission = \"read-only\"\n",
			key:   "agents.coder.workbench.agents.0.permission",
			msg:   "invalid",
		},
		{
			name:  "unknown workbench key",
			table: "[agents.coder]\nmodel = \"m\"\n[agents.coder.workbench]\nwat = true\n",
			key:   "agents.coder.workbench.wat",
			msg:   "unknown key",
		},
		{
			name:  "unknown agent row key",
			table: "[agents.coder]\nmodel = \"m\"\n[[agents.coder.workbench.agents]]\nid = \"codex\"\nwat = 1\n",
			key:   "agents.coder.workbench.agents.0.wat",
			msg:   "unknown key",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			errs := agentKeyErrors(t, tc.table)
			found := findError(errs, tc.key)
			if found == nil {
				t.Fatalf("no error for %s: %v", tc.key, errs)
			}
			if !strings.Contains(found.Msg, tc.msg) {
				t.Fatalf("message = %q, want it to contain %q", found.Msg, tc.msg)
			}
		})
	}

	// A valid full table, including 10 agents at once and an omp profile
	// account, passes.
	valid := `[agents.coder]
model = "m"

[agents.coder.workbench]
enabled = true
max_agents = 10
answers = "full_auto"
folders = ["/tmp"]

[[agents.coder.workbench.agents]]
id = "codex"
account = "work"
permission = "workspace-never"

[[agents.coder.workbench.agents]]
id = "command-code"
permission = "yolo"

[[agents.coder.workbench.agents]]
id = "omp"
account = "profile"
permission = "yolo"

[[agents.coder.workbench.agents]]
id = "dsh"
permission = "ask"
`
	if _, err := loadAgentKeys(t, valid); err != nil {
		t.Fatalf("valid workbench config rejected: %v", err)
	}
}

// TestWorkbenchHomeFolderRefused covers API-WBA-001: the home folder itself is
// not an allowed folder.
func TestWorkbenchHomeFolderRefused(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no user home")
	}
	table := "[agents.coder]\nmodel = \"m\"\n[agents.coder.workbench]\nfolders = [\"" + home + "\"]\n"
	errs := agentKeyErrors(t, table)
	found := findError(errs, "agents.coder.workbench.folders.0")
	if found == nil || !strings.Contains(found.Msg, "home folder") {
		t.Fatalf("errors = %v", errs)
	}
	// The same folder through ~/ is refused too.
	table = "[agents.coder]\nmodel = \"m\"\n[agents.coder.workbench]\nfolders = [\"~/.\"]\n"
	errs = agentKeyErrors(t, table)
	found = findError(errs, "agents.coder.workbench.folders.0")
	if found == nil || !strings.Contains(found.Msg, "home folder") {
		t.Fatalf("tilde home errors = %v", errs)
	}
}
