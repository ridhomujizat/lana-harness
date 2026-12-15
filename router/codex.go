package router

import (
	"fmt"
	"strings"

	"github.com/ridhomujizat/lana-harness/core"
)

// Codex is the built-in provider of ChatGPT (Codex) targets (REQ-CDX-001). It
// always exists. Unlike claude-code and antigravity it is an ordinary API
// connection: its targets are streamed through the Codex adapter, and its
// [providers.codex] table holds settings only.
const Codex = core.CodexProvider

// codexBuiltin checks the optional [providers.codex] table (REQ-CDX-001): it
// must be kind codex (an empty kind means codex) and never sets a home.
func codexBuiltin(pc core.ProviderConfig) (core.ProviderConfig, error) {
	switch {
	case pc.Kind != "" && pc.Kind != core.CodexKind:
		return pc, fmt.Errorf("providers.%s: codex is built in", Codex)
	case strings.TrimSpace(pc.Home) != "":
		return pc, fmt.Errorf("providers.%s.home: not allowed for the built-in account", Codex)
	}
	pc.Kind = core.CodexKind
	return pc, nil
}
