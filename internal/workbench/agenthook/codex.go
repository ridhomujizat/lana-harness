package agenthook

import "errors"

// Codex hooks of spec 90 REQ-WCH-001 and REQ-WCH-002. Codex reads its user
// hooks from $CODEX_HOME/hooks.json, whose shape is the Claude Code
// settings.json hooks object: event name -> array of matcher groups. Lana owns
// only its two entries (SessionStart and PostToolUse) and keeps every other key
// and entry.

// CodexHooksFile is the name of the Codex hooks file in its CODEX_HOME.
const CodexHooksFile = "hooks.json"

// codexSessionStartNeedle identifies Lana's Codex SessionStart hook: its
// command contains this fragment (REQ-WCH-002).
const codexSessionStartNeedle = "workbench hook session-start --agent codex"

// codexPostEditNeedle identifies Lana's Codex PostToolUse hook: its command
// contains this fragment (REQ-WCH-002).
const codexPostEditNeedle = "workbench hook post-edit --agent codex"

// codexEditMatcher is the PostToolUse matcher: the Codex edit tools, apply_patch
// with its Edit and Write aliases (REQ-WCH-002).
const codexEditMatcher = "apply_patch|Edit|Write"

// CodexSessionStartCommand returns the Codex SessionStart hook command of
// REQ-WCH-002. Like Command it checks the Workbench variable in the shell
// first, so outside a pane no lana process runs.
func CodexSessionStartCommand(lanaBinary string) string {
	return codexCommand(lanaBinary, "session-start")
}

// CodexPostEditCommand returns the Codex PostToolUse hook command of
// REQ-WCH-002. Like CodexSessionStartCommand it checks the Workbench variable
// in the shell first.
func CodexPostEditCommand(lanaBinary string) string {
	return codexCommand(lanaBinary, "post-edit")
}

func codexCommand(lanaBinary, event string) string {
	return `[ -n "$LANA_WORKBENCH_SESSION" ] && exec ` + quoteBinary(lanaBinary) +
		" workbench hook " + event + " --agent codex; exit 0"
}

// codexTargets is Lana's two Codex hook entries (REQ-WCH-002). The needles name
// the codex agent, so they never match the Claude Code hooks in the same file.
func codexTargets(lanaBinary string) []hookTarget {
	return []hookTarget{
		{event: "SessionStart", needle: codexSessionStartNeedle, command: CodexSessionStartCommand(lanaBinary)},
		{event: "PostToolUse", matcher: codexEditMatcher, needle: codexPostEditNeedle, command: CodexPostEditCommand(lanaBinary)},
	}
}

// codexRemoveTargets is the event and needle pairs RemoveCodex takes out.
func codexRemoveTargets() []hookTarget {
	return []hookTarget{
		{event: "SessionStart", needle: codexSessionStartNeedle},
		{event: "PostToolUse", needle: codexPostEditNeedle},
	}
}

// codexError maps an invalid settings.json to ErrInvalidHooks, the error of a
// hooks.json (REQ-WCH-002).
func codexError(err error) error {
	if errors.Is(err, ErrInvalidSettings) {
		return ErrInvalidHooks
	}
	return err
}

// InstallCodex adds or updates Lana's SessionStart and PostToolUse hooks in the
// Codex hooks.json at hooksPath (spec 90 REQ-WCH-002). It reports whether it
// changed the file; a second call with the same commands leaves the file
// untouched. A missing file starts from an empty object and its folder is
// created (0700). A file that is not a JSON object is left alone with
// ErrInvalidHooks. Before the first change it writes a copy next to the file as
// hooks.json.lana-bak, once.
func InstallCodex(hooksPath, lanaBinary string) (bool, error) {
	changed, err := installTargets(hooksPath, codexTargets(lanaBinary))
	return changed, codexError(err)
}

// RemoveCodex takes Lana's SessionStart and PostToolUse hooks out of the Codex
// hooks.json at hooksPath (REQ-WCH-002). Every other entry and key is kept. It
// reports whether it changed the file; a missing file or a file without the
// hooks is no change. A file that is not a JSON object is left alone with
// ErrInvalidHooks.
func RemoveCodex(hooksPath string) (bool, error) {
	changed, err := removeTargets(hooksPath, codexRemoveTargets())
	return changed, codexError(err)
}

// InstalledCodex reports whether both of Lana's Codex hooks run lanaBinary in
// the hooks.json at hooksPath (REQ-WCH-002). A missing file is not installed; a
// file that is not a JSON object is ErrInvalidHooks.
func InstalledCodex(hooksPath, lanaBinary string) (bool, error) {
	installed, err := installedTargets(hooksPath, codexTargets(lanaBinary))
	return installed, codexError(err)
}
