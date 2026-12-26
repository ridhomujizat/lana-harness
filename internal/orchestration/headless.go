package orchestration

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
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
		// In print mode Command Code refuses every write and shell command
		// without --yolo. runHeadlessCLI puts such a worker in a sandbox.
		args = []string{"--permission-mode", "plan"}
		if req.Role == RoleWorker {
			args = []string{"--yolo", "--trust"}
		}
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
	return append(args, formatScopedPrompt(req)), nil
}

const sandboxExec = "/usr/bin/sandbox-exec"

// sandboxProfile lets a worker write only to its own folders. The git data of
// the worktree stays read-only: Lana runs git there, outside the sandbox.
const sandboxProfile = `(version 1)
(allow default)
(deny file-write*)
(allow file-write* (subpath (param "WORK")) (subpath (param "EVIDENCE")) (subpath (param "TMP"))
  (subpath (param "CACHE")) (subpath (param "DATA")) (subpath "/dev"))
(deny file-write* (subpath (param "GIT")))
`

// sandboxCommand wraps a worker that runs without permission checks of its own.
func (a *BuiltinCLIAdapter) sandboxCommand(ctx context.Context, req ExecutionRequest, bin string, args []string) (string, []string, error) {
	if a.id != "command-code" || req.Role != RoleWorker {
		return bin, args, nil
	}
	if _, err := os.Stat(sandboxExec); err != nil {
		return "", nil, fmt.Errorf("%s can only work on a Mac, where Lana can limit what it writes. Choose another executor", a.name)
	}
	work := req.WorktreePath
	if work == "" {
		work = req.Workspace
	}
	if work == "" {
		return "", nil, fmt.Errorf("%s needs a project folder to work in", a.name)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", nil, err
	}
	data := filepath.Join(home, ".commandcode")
	if err := os.MkdirAll(data, 0o700); err != nil {
		return "", nil, err
	}
	// Compilers keep their module cache in the per-user cache folder.
	cache := os.TempDir()
	if out, err := exec.CommandContext(ctx, "/usr/bin/getconf", "DARWIN_USER_CACHE_DIR").Output(); err == nil && len(bytes.TrimSpace(out)) > 0 {
		cache = string(bytes.TrimSpace(out))
	}
	evidence := req.EvidenceDir
	if evidence == "" {
		evidence = work
	}
	wrapped := []string{"-p", sandboxProfile}
	for _, d := range [][2]string{{"WORK", work}, {"EVIDENCE", evidence}, {"TMP", os.TempDir()}, {"CACHE", cache}, {"DATA", data}} {
		// The sandbox compares real paths, and /var and /tmp are links.
		dir, err := filepath.EvalSymlinks(d[1])
		if err != nil {
			return "", nil, fmt.Errorf("prepare the %s sandbox: %w", a.name, err)
		}
		if d[0] == "WORK" {
			wrapped = append(wrapped, "-D", "GIT="+filepath.Join(dir, ".git"))
		}
		wrapped = append(wrapped, "-D", d[0]+"="+dir)
	}
	return sandboxExec, append(append(wrapped, bin), args...), nil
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
