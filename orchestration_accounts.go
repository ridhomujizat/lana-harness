package lana

import (
	"fmt"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
)

// Resolve catalog names only at launch. Account directories stay off the wire.
func (rt *Runtime) orchestrationAccountDir(executor, ref string) (string, error) {
	rt.cfgMu.RLock()
	cfg, ok := rt.result.Config.Providers[ref]
	rt.cfgMu.RUnlock()
	if ref == executor {
		return "", nil // Built-in account uses the daemon's environment.
	}
	if !ok || cfg.Kind != executor || cfg.Disabled {
		return "", fmt.Errorf("%s account is unavailable; choose an enabled account", executor)
	}
	switch executor {
	case core.ClaudeCodeKind:
		return llmcall.ClaudeConfigDir(rt.home, ref, cfg), nil
	case core.CodexKind:
		return llmcall.CodexHomeDir(rt.home, ref, cfg), nil
	case core.AntigravityKind:
		return llmcall.AntigravityHomeDir(rt.home, ref, cfg), nil
	}
	return "", fmt.Errorf("%s cannot select a pinned account", executor)
}
