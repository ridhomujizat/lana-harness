package orchestration

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/agyenv"
)

// SetAccountDirectoryResolver connects local catalog references to CLI folders.
func (r *AdapterRegistry) SetAccountDirectoryResolver(resolve func(executor, ref string) (string, error)) {
	for _, adapter := range r.List() {
		if a, ok := adapter.(*BuiltinCLIAdapter); ok {
			a.mu.Lock()
			a.accountDir = resolve
			a.mu.Unlock()
		}
	}
}

func (a *BuiltinCLIAdapter) resolveHeadlessPins(req *ExecutionRequest, resolve func(string, string) (string, error)) error {
	if req.ModelID != "" && (a.id == "dsh" || strings.TrimSpace(req.ModelID) == "") {
		return fmt.Errorf("%s cannot use this pinned model. Remove the model pin or choose another executor", a.name)
	}
	if req.AccountRef == "" {
		return nil
	}
	switch a.id {
	case "claude-code", "codex", "antigravity":
	default:
		return a.accountPinError()
	}
	if resolve != nil && !filepath.IsAbs(req.AccountRef) {
		dir, err := resolve(a.id, req.AccountRef)
		if err != nil {
			return err
		}
		req.AccountRef = dir
	}
	if req.AccountRef != "" {
		info, err := os.Stat(req.AccountRef)
		if err != nil || !info.IsDir() || !filepath.IsAbs(req.AccountRef) {
			return fmt.Errorf("%s account folder is unavailable. Check the pinned account and sign in again", a.name)
		}
	}
	return nil
}

func (a *BuiltinCLIAdapter) accountPinError() error {
	return fmt.Errorf("%s cannot use this pinned account. Remove the account pin or choose another executor", a.name)
}

func (a *BuiltinCLIAdapter) headlessEnv(base []string, dir string) ([]string, error) {
	if dir == "" {
		return base, nil
	}
	if !filepath.IsAbs(dir) {
		return nil, a.accountPinError()
	}
	switch a.id {
	case "claude-code":
		return append(base, "CLAUDE_CONFIG_DIR="+dir, "CLAUDE_SECURESTORAGE_CONFIG_DIR="+dir), nil
	case "codex":
		return append(base, "CODEX_HOME="+dir), nil
	case "antigravity":
		return agyenv.Build(base, dir), nil
	}
	return nil, a.accountPinError()
}

// Command Code's accept-edits mode refuses every shell command in print mode.
// Without this note the worker spends its time on ways around the refusal.
const noShellNote = "\n\nThis run has no shell: every shell command is refused. Do not look for another way to run commands, and do not use a sub-agent for it. Write the files with the file tools, read your code again with care, then finish. Lana runs the build and the checks after you."

func (a *BuiltinCLIAdapter) headlessArgs(req ExecutionRequest) ([]string, error) {
	mode := func(work, review string) string {
		if req.Role == RoleWorker {
			return work
		}
		return review
	}
	var args []string
	switch a.id {
	case "claude-code":
		args = []string{"-p", "--output-format", "text", "--permission-mode", mode("acceptEdits", "plan")}
	case "codex":
		args = []string{"exec", "--sandbox", mode("workspace-write", "read-only")}
	case "antigravity":
		args = []string{"--mode", mode("accept-edits", "plan")}
	case "command-code":
		args = []string{"--permission-mode", mode("accept-edits", "plan")}
	case "omp":
		args = []string{"-p", "--approval-mode", mode("write", "always-ask")}
		if req.Role != RoleWorker {
			args = append(args, "--no-tools", "--tools", "read,grep")
		}
	case "dsh":
		if req.ModelID != "" {
			return nil, fmt.Errorf("dsh cannot use a pinned model. Remove the model pin")
		}
		args = []string{"--profile", "headless"}
	default:
		return nil, fmt.Errorf("executor %s does not support direct headless dispatch", a.id)
	}
	if req.ModelID != "" {
		args = append(args, "--model", req.ModelID)
	}
	// Keep the query next to -p for clients that parse it as a flag value.
	if a.id == "command-code" || a.id == "antigravity" {
		args = append(args, "-p")
	}
	prompt := formatScopedPrompt(req)
	if a.id == "command-code" && req.Role == RoleWorker {
		prompt += noShellNote
	}
	return append(args, prompt), nil
}

func (a *BuiltinCLIAdapter) installHint() string {
	return fmt.Sprintf("%s binary %q is not installed on PATH. Install %s and add %s to the daemon's PATH", a.name, a.binary, a.name, a.binary)
}

func (a *BuiltinCLIAdapter) loginHint() string {
	login := a.binary + " login"
	switch a.id {
	case "claude-code":
		login = "claude auth login"
	case "dsh":
		return "dsh needs authentication. Configure your DeepSeek account in dsh and retry"
	}
	return fmt.Sprintf("%s needs authentication. Run %s for the selected account and retry", a.name, login)
}

// A print client may return a sign-in prompt as a successful, one-line answer.
func signInPrompt(output string) bool {
	line := strings.ToLower(strings.TrimSpace(output))
	if strings.ContainsRune(line, '\n') {
		return false
	}
	for _, marker := range []string{"not logged in", "not signed in", "please log in", "please sign in", "please run /login", "authentication required"} {
		if strings.HasPrefix(line, marker) {
			return true
		}
	}
	return false
}

func (a *BuiltinCLIAdapter) exitDiagnostic(err error, stdout, stderr string) string {
	// Some print clients send sign-in errors to stdout along with task output.
	message := strings.ToLower(stderr + "\n" + stdout)
	for _, line := range strings.Split(message, "\n") {
		if signInPrompt(line) {
			return a.loginHint()
		}
	}
	// A long output is task work that may mention a login, not a sign-in error.
	if len(message) > 600 {
		message = ""
	}
	for _, marker := range []string{
		"not logged in", "not signed in", "signed out", "log in", "login", "sign in",
		"unauthorized", "unauthenticated", "authentication", "credentials",
		"api key", "api_key", "token expired", "expired token", "401",
	} {
		if strings.Contains(message, marker) {
			return a.loginHint()
		}
	}
	detail := strings.TrimSpace(stderr)
	if detail == "" {
		detail = err.Error()
	}
	return fmt.Sprintf("%s exited with error: %s", a.name, RedactSensitive(detail))
}
