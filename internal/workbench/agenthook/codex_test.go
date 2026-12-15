package agenthook

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Spec 90 REQ-WCH-002: the Codex commands name the codex agent and quote the
// binary, like the Claude Code commands.
func TestCodexCommands(t *testing.T) {
	const bin = "/opt/lana/bin/lana"
	if got, want := CodexSessionStartCommand(bin),
		`[ -n "$LANA_WORKBENCH_SESSION" ] && exec '/opt/lana/bin/lana' workbench hook session-start --agent codex; exit 0`; got != want {
		t.Fatalf("CodexSessionStartCommand = %q, want %q", got, want)
	}
	if got, want := CodexPostEditCommand(bin),
		`[ -n "$LANA_WORKBENCH_SESSION" ] && exec '/opt/lana/bin/lana' workbench hook post-edit --agent codex; exit 0`; got != want {
		t.Fatalf("CodexPostEditCommand = %q, want %q", got, want)
	}
	if got := CodexPostEditCommand("/Users/o'brien/bin/lana"); !strings.Contains(got, `'/Users/o'\''brien/bin/lana'`) {
		t.Fatalf("CodexPostEditCommand %q does not escape the single quote", got)
	}
}

// Spec 90 REQ-WCH-002: install into a missing file creates both entries and the
// folder, and a second install is a no-op.
func TestInstallCodexMissingFileCreatesBothEntries(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "nested")
	path := filepath.Join(dir, CodexHooksFile)
	const bin = "/opt/lana/lana"

	changed, err := InstallCodex(path, bin)
	if err != nil || !changed {
		t.Fatalf("InstallCodex = %v, %v", changed, err)
	}
	info, err := os.Stat(dir)
	if err != nil || info.Mode().Perm() != dirMode {
		t.Fatalf("folder mode = %v, %v", info, err)
	}
	if got := readHookCommands(t, path, "SessionStart"); len(got) != 1 || got[0] != CodexSessionStartCommand(bin) {
		t.Fatalf("SessionStart commands = %q", got)
	}
	if got := readHookCommands(t, path, "PostToolUse"); len(got) != 1 || got[0] != CodexPostEditCommand(bin) {
		t.Fatalf("PostToolUse commands = %q", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"matcher": "apply_patch|Edit|Write"`) {
		t.Fatalf("the PostToolUse matcher is missing:\n%s", data)
	}

	if changed, err := InstallCodex(path, bin); err != nil || changed {
		t.Fatalf("second InstallCodex = %v, %v, want no change", changed, err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := InstallCodex(path, bin); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("a repeated InstallCodex rewrote the file")
	}
}

// Spec 90 REQ-WCH-002: install keeps a foreign PostToolUse entry and every
// other top-level key, and writes the backup as hooks.json.lana-bak once.
func TestInstallCodexKeepsForeignEntryAndKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), CodexHooksFile)
	const original = `{
  "model": "gpt-5",
  "hooks": {
    "PostToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "other-tool edit"}]}
    ]
  },
  "statusLine": {"type": "command", "command": "x"}
}
`
	writeFile(t, path, original, 0o600)
	const bin = "/opt/lana/lana"

	changed, err := InstallCodex(path, bin)
	if err != nil || !changed {
		t.Fatalf("InstallCodex = %v, %v", changed, err)
	}
	backup, err := os.ReadFile(path + backupSuffix)
	if err != nil || string(backup) != original {
		t.Fatalf("backup = %q, %v", backup, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), "hooks.json.lana-bak")); err != nil {
		t.Fatalf("the backup is not hooks.json.lana-bak: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)
	for _, key := range []string{`"model"`, `"statusLine"`, "other-tool edit"} {
		if !strings.Contains(out, key) {
			t.Fatalf("installed file lost %q:\n%s", key, out)
		}
	}
	if strings.Index(out, "other-tool edit") >= strings.Index(out, "workbench hook post-edit --agent codex") {
		t.Fatalf("the foreign entry moved after Lana's:\n%s", out)
	}
	if got := readHookCommands(t, path, "PostToolUse"); len(got) != 2 || got[0] != "other-tool edit" || got[1] != CodexPostEditCommand(bin) {
		t.Fatalf("PostToolUse commands = %q", got)
	}
}

// Spec 90 REQ-WCH-002: remove takes out only Lana's two entries and keeps the
// foreign one and the other keys.
func TestRemoveCodexKeepsOthers(t *testing.T) {
	path := filepath.Join(t.TempDir(), CodexHooksFile)
	const original = `{
  "model": "gpt-5",
  "hooks": {
    "PostToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "other-tool edit"}]}
    ]
  }
}
`
	writeFile(t, path, original, 0o600)
	const bin = "/opt/lana/lana"
	if _, err := InstallCodex(path, bin); err != nil {
		t.Fatal(err)
	}

	changed, err := RemoveCodex(path)
	if err != nil || !changed {
		t.Fatalf("RemoveCodex = %v, %v", changed, err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := string(data)
	if strings.Contains(out, "workbench hook session-start --agent codex") ||
		strings.Contains(out, "workbench hook post-edit --agent codex") {
		t.Fatalf("RemoveCodex left a Lana hook:\n%s", out)
	}
	if !strings.Contains(out, "other-tool edit") || !strings.Contains(out, `"model"`) {
		t.Fatalf("RemoveCodex dropped an unrelated key:\n%s", out)
	}
	if got := readHookCommands(t, path, "PostToolUse"); len(got) != 1 || got[0] != "other-tool edit" {
		t.Fatalf("PostToolUse commands = %q", got)
	}
	if changed, err := RemoveCodex(path); err != nil || changed {
		t.Fatalf("second RemoveCodex = %v, %v, want no change", changed, err)
	}
}

// Spec 90 REQ-WCH-002: installed checks both hooks and the exact binary.
func TestInstalledCodexTrueAndFalse(t *testing.T) {
	path := filepath.Join(t.TempDir(), CodexHooksFile)
	const bin = "/opt/lana/lana"

	if installed, err := InstalledCodex(path, bin); err != nil || installed {
		t.Fatalf("missing file InstalledCodex = %v, %v, want false", installed, err)
	}
	if _, err := InstallCodex(path, bin); err != nil {
		t.Fatal(err)
	}
	if installed, err := InstalledCodex(path, bin); err != nil || !installed {
		t.Fatalf("InstalledCodex = %v, %v, want true", installed, err)
	}
	if installed, err := InstalledCodex(path, "/other/lana"); err != nil || installed {
		t.Fatalf("InstalledCodex for another binary = %v, %v, want false", installed, err)
	}

	// Only the SessionStart hook is not installed enough.
	only := filepath.Join(t.TempDir(), CodexHooksFile)
	writeFile(t, only, `{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":`+jsonStringForTest(CodexSessionStartCommand(bin))+`}]}]}}`, 0o600)
	if installed, err := InstalledCodex(only, bin); err != nil || installed {
		t.Fatalf("SessionStart only InstalledCodex = %v, %v, want false", installed, err)
	}
}

// Spec 90 REQ-WCH-002: a binary path change updates both commands in place.
func TestInstallCodexFixesCommandsWhenBinaryMoved(t *testing.T) {
	path := filepath.Join(t.TempDir(), CodexHooksFile)
	if _, err := InstallCodex(path, "/old/lana"); err != nil {
		t.Fatal(err)
	}
	if installed, err := InstalledCodex(path, "/old/lana"); err != nil || !installed {
		t.Fatalf("InstalledCodex old = %v, %v", installed, err)
	}
	changed, err := InstallCodex(path, "/new/lana")
	if err != nil || !changed {
		t.Fatalf("InstallCodex moved = %v, %v", changed, err)
	}
	if got := readHookCommands(t, path, "SessionStart"); len(got) != 1 || got[0] != CodexSessionStartCommand("/new/lana") {
		t.Fatalf("SessionStart commands = %q", got)
	}
	if got := readHookCommands(t, path, "PostToolUse"); len(got) != 1 || got[0] != CodexPostEditCommand("/new/lana") {
		t.Fatalf("PostToolUse commands = %q", got)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "/old/lana") {
		t.Fatalf("the old binary path is still in the file:\n%s", data)
	}
}

// Spec 90 REQ-WCH-002: an unusable hooks.json is left alone with
// ErrInvalidHooks.
func TestInstallCodexInvalidFileLeftAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), CodexHooksFile)
	writeFile(t, path, "[1,2,3]", 0o600)
	if _, err := InstallCodex(path, "/opt/lana"); !errors.Is(err, ErrInvalidHooks) {
		t.Fatalf("InstallCodex err = %v, want ErrInvalidHooks", err)
	}
	if _, err := RemoveCodex(path); !errors.Is(err, ErrInvalidHooks) {
		t.Fatalf("RemoveCodex err = %v, want ErrInvalidHooks", err)
	}
	if _, err := InstalledCodex(path, "/opt/lana"); !errors.Is(err, ErrInvalidHooks) {
		t.Fatalf("InstalledCodex err = %v, want ErrInvalidHooks", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "[1,2,3]" {
		t.Fatalf("file changed: %q, %v", data, err)
	}
}
