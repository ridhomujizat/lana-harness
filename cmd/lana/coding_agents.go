package main

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/ridhomujizat/lana-harness/internal/claudeshare"
	"github.com/ridhomujizat/lana-harness/internal/memoryagents"
	"github.com/ridhomujizat/lana-harness/internal/workbench/agenthook"
	"github.com/ridhomujizat/lana-harness/web"
)

// memoryAgents lists the coding agents of this laptop with the files that hold
// their hooks and MCP servers (spec 97 REQ-MSY-050). Every account has its own
// hook file. The MCP servers of the owner's own folder reach the accounts by
// the mirror of spec 81 and the links of specs 77 and 88.
func memoryAgents(home string, agyInstalled func() bool) func() []memoryagents.Agent {
	folders := workbenchHookFolders(home, func() bool { return true })
	return func() []memoryagents.Agent {
		hooks := map[string][]string{}
		for _, f := range folders() {
			switch f.Kind {
			case web.AgentHookAntigravity:
				hooks["agy"] = append(hooks["agy"], filepath.Join(f.Dir, agenthook.AgyHooksFile))
			case web.AgentHookCodex:
				hooks["codex"] = append(hooks["codex"], filepath.Join(f.Dir, agenthook.CodexHooksFile))
			default:
				hooks["claude"] = append(hooks["claude"], filepath.Join(f.Dir, "settings.json"))
			}
		}
		userHome, _ := os.UserHomeDir()
		agy := agenthook.AgyConfigDir(userHome)
		codex := claudeshare.CodexOwnerHome()
		return []memoryagents.Agent{
			{Reader: "claude", Hooks: hooks["claude"], MCP: defaultClaudeJSON(),
				Found: anyExists(defaultClaudeDir(), defaultClaudeJSON()) || onPath("claude")},
			{Reader: "codex", Hooks: hooks["codex"], MCP: filepath.Join(codex, "config.toml"), Found: anyExists(codex)},
			// The same check as the Workbench hooks, so both parts go together.
			{Reader: "agy", Hooks: hooks["agy"], MCP: filepath.Join(agy, "mcp_config.json"), Found: agyInstalled()},
		}
	}
}

func anyExists(paths ...string) bool {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func onPath(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// stableBinaryPath prefers a link to the running lana over its real path. A
// real path in the Nix store changes with every update, the link does not.
func stableBinaryPath(binary string) string {
	var links []string
	if home, err := os.UserHomeDir(); err == nil {
		links = append(links, filepath.Join(home, ".local", "bin", "lana"))
	}
	if path, err := exec.LookPath("lana"); err == nil && filepath.IsAbs(path) {
		links = append(links, path)
	}
	for _, link := range links {
		if target, err := filepath.EvalSymlinks(link); err == nil && target == binary {
			return link
		}
	}
	return binary
}
