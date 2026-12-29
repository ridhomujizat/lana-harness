package orchestration

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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

// planEnv leaves out the API keys that make a tool pay for each call although it
// is signed in with a plan. A step of a Project never does that by itself.
func (a *BuiltinCLIAdapter) planEnv(base []string) []string {
	keys := map[string][]string{
		"claude-code": {"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"},
		"codex":       {"CODEX_API_KEY"},
	}[a.id]
	return slices.DeleteFunc(slices.Clone(base), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return slices.Contains(keys, name)
	})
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

// goCaches moves the caches of Go to the temporary folder. A sandbox refuses
// writes to the usual ones, and a worker then puts them inside the project. The
// owner's modules serve as the first source. A worker without a network keeps
// the owner's module folder, which it can read.
func goCaches(ctx context.Context, offline bool) []string {
	if !hasSandbox() {
		return nil
	}
	dir := filepath.Join(os.TempDir(), "lana-go")
	env := []string{"GOCACHE=" + filepath.Join(dir, "build")}
	out, err := exec.CommandContext(ctx, "go", "env", "GOMODCACHE", "GOPROXY").Output()
	mod, proxy, ok := strings.Cut(strings.TrimSpace(string(out)), "\n")
	if err != nil || !ok || offline {
		return env
	}
	saved := url.URL{Scheme: "file", Path: filepath.Join(mod, "cache", "download")}
	return append(env, "GOMODCACHE="+filepath.Join(dir, "mod"), "GOPROXY="+saved.String()+","+proxy)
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
		args = []string{"-p", "--output-format", "stream-json", "--verbose", "--permission-mode", mode("acceptEdits", "plan")}
		if a.skipsPermissions(req.Role) {
			args = []string{"-p", "--output-format", "stream-json", "--verbose", "--dangerously-skip-permissions"}
		}
		if req.Scope.Kind == ScopeProject {
			// Lana gives out the steps. "=" keeps the prompt out of this list.
			args = append(args, "--disallowedTools=Agent,Task")
		}
		if req.ResumeSessionID != "" {
			args = append(args, "--resume", req.ResumeSessionID)
		} else if req.ConversationID != "" {
			args = append(args, "--session-id", req.ConversationID)
		}
	case "codex":
		// A project may have no git. The sandbox still limits Codex to its folder.
		args = []string{"exec", "--sandbox", mode("workspace-write", "read-only"), "--skip-git-repo-check"}
		if req.Role == RoleWorker && req.EvidenceDir != "" {
			// Its sandbox covers the project folder only, and proof goes elsewhere.
			args = append(args, "--add-dir", req.EvidenceDir)
		}
	case "antigravity":
		args = []string{"--mode", "plan"}
		if a.skipsPermissions(req.Role) {
			args = []string{"--dangerously-skip-permissions"}
		} else if req.Role == RoleWorker {
			// Its own sandbox holds the commands. In "accept-edits" the first
			// refused command ends the whole run without an answer.
			args = []string{"--mode", "auto", "--sandbox"}
			if req.EvidenceDir != "" {
				args = append(args, "--add-dir", req.EvidenceDir)
			}
		} else if req.Role == RoleReviewer && req.EvidenceDir != "" {
			// One refused look at the proof ends the run without an answer.
			args = append(args, "--add-dir", filepath.Dir(req.EvidenceDir))
		}
	case "command-code":
		// Both modes only read. "plan" ends the whole run at the first refused
		// call, such as a look at the evidence folder, and gives no answer.
		args = []string{"--permission-mode", "dont-ask"}
		if a.skipsPermissions(req.Role) {
			args = []string{"--yolo", "--trust"}
		}
	case "omp":
		args = []string{"-p", "--approval-mode", mode("write", "always-ask")}
		if req.Role != RoleWorker {
			args = append(args, "--no-tools", "--tools", "read,grep")
		}
	case "dsh":
		if req.ModelID != "" || req.Effort != "" {
			return nil, fmt.Errorf("dsh cannot use a pinned model. Remove the model pin")
		}
		args = []string{"--profile", "headless"}
	default:
		return nil, fmt.Errorf("executor %s does not support direct headless dispatch", a.id)
	}
	model, effort := req.ModelID, req.Effort
	if a.id == "antigravity" && model != "" && effort != "" {
		// agy lists one model per effort, such as gemini-4-neon-high.
		model, effort = model+"-"+effort, ""
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		switch a.id {
		case "codex":
			args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", effort))
		case "omp":
			args = append(args, "--thinking", effort)
		default:
			args = append(args, "--effort", effort)
		}
	}
	// Command Code print mode stops after 100 turns by default and has no unlimited value.
	const commandCodeMaxTurns = "1000000"
	switch a.id {
	case "command-code":
		args = append(args, "--output-format", "json", "--max-turns", commandCodeMaxTurns)
	case "antigravity":
		args = append(args, "--output-format", "stream-json")
	}
	// Keep the query next to -p for clients that parse it as a flag value.
	if a.id == "command-code" || a.id == "antigravity" {
		args = append(args, "-p")
	}
	prompt := formatScopedPrompt(req)
	if req.ResumeSessionID != "" {
		prompt = resumePrompt(req)
	}
	if a.id == "antigravity" && req.Role == RoleWorker && !a.skipsPermissions(req.Role) {
		// One refused look outside the folder ends the run without an answer.
		prompt += insideOnly
	}
	if a.id == "antigravity" && req.Role == RoleReviewer {
		prompt += insideReview
	}
	return append(args, fitArgument(prompt)), nil
}

// maxArgument is below the 128 KiB that Linux allows for one argument.
const maxArgument = 120 << 10

// fitArgument leaves out the middle of a prompt that no program could get.
func fitArgument(s string) string {
	if len(s) <= maxArgument {
		return s
	}
	const head, note = maxArgument / 3, "\n\n[Lana left out a part here, because the text was too long. Read the files instead.]\n\n"
	return strings.ToValidUTF8(s[:head], "") + note + strings.ToValidUTF8(s[len(s)-(maxArgument-head-len(note)):], "")
}

const insideReview = "\n\nRead only inside the current folder and the proof files named above. Nobody can approve a look at any other folder, and one refused call ends this run."

const insideOnly = "\n\nRead and write only inside the current folder, with relative paths. Nobody can approve a look at any other folder, and one refused call ends this run."

const sandboxExec = "/usr/bin/sandbox-exec"

// sandboxCommand wraps a worker that runs without permission checks of its own,
// so macOS keeps its writes inside the step's folders and the tool's own data.
// The git data of the worktree stays read-only: Lana runs git there, outside
// the sandbox. So do the tool's settings and hooks, which later runs obey.
func (a *BuiltinCLIAdapter) sandboxCommand(ctx context.Context, req ExecutionRequest, bin string, args []string) (string, []string, error) {
	if !a.skipsPermissions(req.Role) {
		return bin, args, nil
	}
	if !hasSandbox() {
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
	writable := []string{work, os.TempDir()}
	if req.EvidenceDir != "" {
		writable = append(writable, req.EvidenceDir)
	}
	// Compilers keep their module cache in the per-user cache folder.
	if out, err := exec.CommandContext(ctx, "/usr/bin/getconf", "DARWIN_USER_CACHE_DIR").Output(); err == nil && len(bytes.TrimSpace(out)) > 0 {
		writable = append(writable, string(bytes.TrimSpace(out)))
	}
	var data, files, locked []string
	switch a.id {
	case "command-code":
		data = []string{filepath.Join(home, ".commandcode")}
	case "antigravity":
		if req.AccountRef != "" {
			home = req.AccountRef
		}
		data = []string{filepath.Join(home, ".gemini")}
		locked = []string{"GEMINI.md", "config"}
	case "claude-code":
		// Every account shares the history in the default folder.
		data = []string{filepath.Join(home, ".claude")}
		if req.AccountRef != "" {
			data = append(data, req.AccountRef)
		} else {
			files = []string{filepath.Join(home, ".claude.json")}
		}
		locked = []string{"settings.json", "settings.local.json", "CLAUDE.md", "hooks", "plugins", "skills", "agents", "commands"}
	}
	for _, dir := range data {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", nil, err
		}
	}
	var params []string
	rule := func(filter, path string) string {
		name := fmt.Sprintf("P%d", len(params)/2)
		params = append(params, "-D", name+"="+path)
		return fmt.Sprintf(" (%s (param %q))", filter, name)
	}
	allow, deny := ` (subpath "/dev")`, ""
	for _, dir := range append(writable, data...) {
		// The sandbox compares real paths, and /var and /tmp are links.
		path, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return "", nil, fmt.Errorf("prepare the %s sandbox: %w", a.name, err)
		}
		allow += rule("subpath", path)
		if dir == work {
			deny += rule("subpath", filepath.Join(path, ".git"))
		}
		if slices.Contains(data, dir) {
			for _, name := range locked {
				deny += rule("subpath", filepath.Join(path, name))
			}
		}
	}
	for _, file := range files {
		// The tool replaces this file through a neighbour with a longer name.
		dir, err := filepath.EvalSymlinks(filepath.Dir(file))
		if err != nil {
			return "", nil, fmt.Errorf("prepare the %s sandbox: %w", a.name, err)
		}
		allow += rule("prefix", filepath.Join(dir, filepath.Base(file)))
	}
	profile := "(version 1)(allow default)(deny file-write*)(allow file-write*" + allow + ")(deny file-write*" + deny + ")"
	return sandboxExec, append(append(append([]string{"-p", profile}, params...), bin), args...), nil
}

// cannotWork tells why a tool may review but not change files on this laptop.
func cannotWork(a Adapter) string {
	if c, ok := a.(*BuiltinCLIAdapter); ok && c.skipsPermissions(RoleWorker) && !hasSandbox() {
		return c.name + " can only change files on a Mac, where Lana can limit what it writes"
	}
	return ""
}

var hasSandbox = func() bool {
	_, err := os.Stat(sandboxExec)
	return err == nil
}

// skipsPermissions reports whether the tool works without asking. In print mode
// nobody can answer: Command Code then refuses every write, Claude Code and
// Antigravity refuse most shell commands. Codex brings its own sandbox.
func (a *BuiltinCLIAdapter) skipsPermissions(role string) bool {
	if role != RoleWorker {
		return false
	}
	switch a.id {
	case "command-code":
		return true
	case "claude-code", "antigravity":
		return hasSandbox()
	}
	return false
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
	// Claude Code says on stdout that the plan ran out, as its last line.
	said := strings.TrimSpace(stdout)
	said = said[strings.LastIndexByte(said, '\n')+1:]
	for _, text := range []string{errorLines(stderr), said} {
		if len(text) < 1600 && quotaText.MatchString(text) {
			return fmt.Sprintf("%s exited with error: %s", a.name, RedactSensitive(text))
		}
	}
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
	detail := errorLines(stderr)
	if detail == "" {
		detail = err.Error()
	}
	return fmt.Sprintf("%s exited with error: %s", a.name, RedactSensitive(detail))
}

// errorLines returns what went wrong from the error output of a client. Codex
// also prints its whole prompt there, so its own ERROR lines are enough; the
// end of any other long output holds the reason.
func errorLines(stderr string) string {
	var found []string
	for line := range strings.SplitSeq(stderr, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "ERROR") && !slices.Contains(found, line) {
			found = append(found, line)
		}
	}
	detail := strings.TrimSpace(stderr)
	if len(found) > 0 {
		detail = strings.Join(found, "\n")
	}
	if r := []rune(detail); len(r) > 1500 {
		detail = "…" + string(r[len(r)-1500:])
	}
	return detail
}
