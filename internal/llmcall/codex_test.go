package llmcall

import (
	"path/filepath"
	"testing"

	"github.com/ridhomujizat/lana-harness/core"
)

// REQ-CDX-001: the built-in account reads $CODEX_HOME when set (with a leading
// ~ expanded), else ~/.codex; a named account's home expands ~ and $LANA_HOME,
// else $LANA_HOME/codex/<name>.
func TestCodexHomeDir(t *testing.T) {
	lanaHome := t.TempDir()
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)

	t.Setenv("CODEX_HOME", "~/codex-home")
	if got := CodexHomeDir(lanaHome, CodexProvider, core.ProviderConfig{Home: "/ignored"}); got != filepath.Join(userHome, "codex-home") {
		t.Fatalf("built-in with CODEX_HOME = %q", got)
	}
	t.Setenv("CODEX_HOME", "/abs/codex")
	if got := CodexHomeDir(lanaHome, "", core.ProviderConfig{}); got != "/abs/codex" {
		t.Fatalf("built-in absolute CODEX_HOME = %q", got)
	}
	t.Setenv("CODEX_HOME", "")
	if got := CodexHomeDir(lanaHome, CodexProvider, core.ProviderConfig{}); got != filepath.Join(userHome, ".codex") {
		t.Fatalf("built-in default = %q", got)
	}
	if got := CodexHomeDir(lanaHome, "codex-2", core.ProviderConfig{}); got != filepath.Join(lanaHome, "codex", "codex-2") {
		t.Fatalf("named default = %q", got)
	}
	if got := CodexHomeDir(lanaHome, "codex-2", core.ProviderConfig{Home: "$LANA_HOME/h/2"}); got != filepath.Join(lanaHome, "h", "2") {
		t.Fatalf("named lana home = %q", got)
	}
	if got := CodexHomeDir(lanaHome, "codex-2", core.ProviderConfig{Home: "~/codex-2"}); got != filepath.Join(userHome, "codex-2") {
		t.Fatalf("named tilde = %q", got)
	}
	if got := CodexHomeDir(lanaHome, "codex-2", core.ProviderConfig{Home: "/abs/codex"}); got != "/abs/codex" {
		t.Fatalf("named absolute = %q", got)
	}
}
