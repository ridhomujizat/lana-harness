package agentcontrol

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/ridhomujizat/lana-harness/internal/pathguard"
)

// ClassifyAsk is what the classifier reads about one ask. Command is the full
// command from the transcript when the tool wrote it there; ScreenText is the
// text the pane showed; ToolName and Path are a file tool's target.
type ClassifyAsk struct {
	Kind       string
	Title      string
	Body       string
	Lines      []string
	Options    []AskOption
	Command    string
	ScreenText string
	ToolName   string
	Path       string
	WorkingDir string
	CutOff     bool
}

// Classification is the full result of the rule.
type Classification struct {
	Class   string
	Reason  string
	Outside bool
}

// Classifier runs the strict allowlist rule approved by the owner on
// 30 Dec 2026 (REQ-WBA-040). Hardline is tools/permission.MatchHardline; Home
// is the owner's home for ~ expansion.
type Classifier struct {
	Hardline Hardline
	Home     string
}

// Classify classes an ask with the default rule and no external hardline
// matcher. It matches the design's Classify(ask, folder, tool) signature.
func Classify(ask ClassifyAsk, folder, tool string) (class, reason string) {
	r := Classifier{}.Detailed(ask, folder, tool)
	return r.Class, r.Reason
}

// Classify classes an ask and returns its reason.
func (c Classifier) Classify(ask ClassifyAsk, folder, tool string) (class, reason string) {
	r := c.Detailed(ask, folder, tool)
	return r.Class, r.Reason
}

func lightClass(reason string) Classification {
	return Classification{Class: ClassLight, Reason: reason}
}

func heavyClass(reason string, outside bool) Classification {
	return Classification{Class: ClassHeavy, Reason: reason, Outside: outside}
}

func heavyOutside(reason string) Classification {
	return Classification{Class: ClassHeavy, Reason: reason, Outside: true}
}

// Detailed runs the strict rule. Only a simple plain line whose program,
// subcommand and flags are on the explicit list, with every path inside the
// folder and not secret-like, is light. Everything else is heavy; outside is
// the default so Full auto can never answer an ask that was not proven inside.
func (c Classifier) Detailed(ask ClassifyAsk, folder, tool string) Classification {
	folderResolved := c.resolveFolder(folder)
	if folderResolved == "" {
		return heavyOutside("the folder cannot be read")
	}
	if ask.CutOff {
		return heavyOutside("the text is cut off")
	}
	if ask.Kind == AskKindQuestion {
		return heavyClass("question", false)
	}
	text := askText(ask)
	toolName := strings.TrimSpace(ask.ToolName)
	path := strings.TrimSpace(ask.Path)
	command := strings.Trim(ask.Command, " ")
	cwd := folderResolved
	if wd := strings.TrimSpace(ask.WorkingDir); wd != "" {
		resolved, p := c.resolvePath(wd, folderResolved, folderResolved)
		if p != nil {
			return *p
		}
		cwd = resolved
	}
	trustPrompt := isTrustPrompt(ask)
	if command == "" && toolName == "" && path == "" && !trustPrompt {
		command = strings.Trim(ask.ScreenText, " ")
		if command == "" {
			command = strings.TrimSpace(text)
		}
	}
	if command != "" {
		if m := c.matchHardlineBash(command, cwd); m != nil {
			return *m
		}
		if secretInCommand(command) {
			return heavyOutside("credentials")
		}
	}
	if toolName != "" && path != "" {
		if m := c.matchHardlineTool(toolName, path, folderResolved); m != nil {
			return *m
		}
	}
	if ask.ScreenText != "" && command != "" {
		if !strings.Contains(normalizeSpace(ask.ScreenText), normalizeSpace(command)) {
			return heavyOutside("the screen does not match the command")
		}
	}
	if command == "" && toolName == "" && trustPrompt {
		return lightClass("trust folder")
	}
	if command != "" {
		return c.classifyCommand(command, folderResolved, cwd)
	}
	if toolName != "" {
		return c.classifyTool(toolName, path, folderResolved)
	}
	return heavyOutside("unknown request")
}

// isTrustPrompt reports whether an ask is a coding tool's folder trust prompt:
// Claude Code says "trust this folder", "trust the files in this folder" or
// "trust this repository", and Antigravity says "trust the contents of this
// project". A "Yes, I trust ..." option also settles the wording. Only dialog
// chrome (title, option labels and option lines) is read; text that is part of
// a shell command is never taken for a trust prompt.
func isTrustPrompt(ask ClassifyAsk) bool {
	for _, opt := range ask.Options {
		if isTrustAnswer(opt.Label) {
			return true
		}
	}
	for _, line := range ask.Lines {
		lower := strings.ToLower(stripOptionNumber(line))
		if isTrustAnswer(lower) || isTrustQuestion(lower) {
			return true
		}
	}
	title := strings.ToLower(strings.TrimSpace(ask.Title))
	switch title {
	case "trust this folder?", "trust this repository?", "trust this workspace?":
		return true
	}
	if strings.HasPrefix(title, "do you trust ") || strings.HasPrefix(title, "do you want to trust ") {
		return true
	}
	return false
}

func isTrustAnswer(label string) bool {
	lower := strings.ToLower(strings.TrimSpace(label))
	if strings.ContainsAny(lower, ";&|`$()<>") {
		return false
	}
	switch lower {
	case "yes, i trust this folder", "yes, i trust this repository", "yes, i trust this workspace",
		"yes, i trust the files in this folder", "yes, i trust the contents of this project",
		"trust and continue":
		return true
	}
	return false
}

func isTrustQuestion(line string) bool {
	lower := strings.ToLower(strings.TrimSpace(line))
	if !strings.HasSuffix(lower, "?") || strings.ContainsAny(lower, ";&|`$()<>") {
		return false
	}
	return strings.HasPrefix(lower, "do you trust ") || strings.HasPrefix(lower, "trust this ")
}

func stripOptionNumber(line string) string {
	t := strings.TrimSpace(line)
	for _, prefix := range []string{"❯ ", "› ", "> "} {
		t = strings.TrimSpace(strings.TrimPrefix(t, prefix))
	}
	i := 0
	for i < len(t) && t[i] >= '0' && t[i] <= '9' {
		i++
	}
	if i > 0 && i < len(t) && (t[i] == '.' || t[i] == ')') {
		t = strings.TrimSpace(t[i+1:])
	}
	return t
}

func askText(ask ClassifyAsk) string {
	parts := []string{ask.Title, ask.Body}
	parts = append(parts, ask.Lines...)
	if ask.ScreenText != "" {
		parts = append(parts, ask.ScreenText)
	}
	return strings.Join(nonEmptyStrings(parts), "\n")
}

func nonEmptyStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func (c Classifier) resolveFolder(folder string) string {
	if strings.TrimSpace(folder) == "" {
		return ""
	}
	full := c.expandHome(folder)
	resolved, err := pathguard.Resolve(filepath.Clean(full))
	if err != nil {
		return ""
	}
	return resolved
}

func (c Classifier) expandHome(path string) string {
	home := c.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if path == "~" {
		return home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:])
	}
	return path
}

// matchHardlineBash calls the injected hardline matcher for a shell command.
// Every hardline match is heavy and outside, so Full auto cannot answer it.
func (c Classifier) matchHardlineBash(command, folder string) *Classification {
	if c.Hardline == nil {
		return nil
	}
	input, err := json.Marshal(map[string]string{"command": command})
	if err != nil {
		return nil
	}
	m := c.Hardline.Match("bash", input, folder, c.Home)
	if m == nil {
		return nil
	}
	out := heavyOutside("hardline: " + m.Reason)
	return &out
}

func (c Classifier) matchHardlineTool(toolName, path, folder string) *Classification {
	if c.Hardline == nil {
		return nil
	}
	lower := strings.ToLower(toolName)
	hlTool := ""
	switch lower {
	case "read", "glob", "grep":
		hlTool = "read_file"
	case "write", "edit", "multiedit", "notebookedit":
		hlTool = "write_file"
	default:
		return nil
	}
	input, err := json.Marshal(map[string]string{"path": path})
	if err != nil {
		return nil
	}
	m := c.Hardline.Match(hlTool, input, folder, c.Home)
	if m == nil {
		return nil
	}
	out := heavyOutside("hardline: " + m.Reason)
	return &out
}

func (c Classifier) classifyTool(toolName, path, folder string) Classification {
	lower := strings.ToLower(strings.TrimSpace(toolName))
	if strings.HasPrefix(lower, "mcp__") || strings.HasPrefix(lower, "mcp_") || lower == "mcp" {
		return heavyOutside("MCP tool")
	}
	switch lower {
	case "read", "ls", "glob", "grep", "notebookread":
		if path == "" {
			return heavyOutside("a file read without a path")
		}
		if p := c.toolPathsProblem(path, folder); p != nil {
			return *p
		}
		return lightClass("read")
	case "write", "edit", "multiedit", "notebookedit":
		if path == "" {
			return heavyOutside("a file edit without a path")
		}
		if p := c.toolPathsProblem(path, folder); p != nil {
			return *p
		}
		return lightClass("edit")
	case "webfetch", "websearch":
		return heavyOutside("web fetch")
	default:
		return heavyOutside("unknown tool " + toolName)
	}
}

func (c Classifier) toolPathsProblem(path, folder string) *Classification {
	for _, p := range strings.Split(path, "\n") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if res := c.checkPath(p, folder, folder); res != nil {
			return res
		}
	}
	return nil
}

// secretInCommand finds a secret-like token or a git rev:path secret before
// the strict line check, so a secret stays heavy for the credentials reason
// even when the line also has a special character such as ~.
func secretInCommand(command string) bool {
	fields := strings.FieldsFunc(command, func(r rune) bool {
		switch r {
		case ' ', '\t', '\n', '\r', '"', '\'', ';', '|', '&', '<', '>', '(', ')', '`', '$', '\\', '=', '#':
			return true
		}
		return false
	})
	for _, f := range fields {
		if isSecretLike(f) {
			return true
		}
		if strings.Contains(f, ":") {
			for _, part := range strings.Split(f, ":") {
				if part != "" && isSecretLike(part) {
					return true
				}
			}
		}
	}
	return false
}

// isPlainChar is the whole alphabet of a light command line: letters, digits,
// spaces and a little punctuation. Everything else makes the line heavy.
func isPlainChar(c byte) bool {
	switch {
	case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		return true
	}
	switch c {
	case ' ', '.', '_', '-', '/', ':', ',', '@', '+', '=':
		return true
	}
	return false
}

func specialReason(c byte, line string, i int) string {
	switch c {
	case '#':
		return "comment"
	case '$':
		if i+1 < len(line) && line[i+1] == '(' {
			return "command substitution"
		}
		return "variable expansion"
	case '`':
		return "command substitution"
	case '<', '>':
		return "redirect"
	case ';', '|', '&':
		return "command separator"
	case '\\':
		return "escape"
	case '(', ')':
		return "subshell"
	case '{', '}':
		return "brace expansion"
	case '*', '?', '[', ']':
		return "glob"
	case '~':
		return "home path"
	case '!':
		return "history expansion"
	}
	if c < 0x20 || c == 0x7f {
		return "control character"
	}
	return "special character"
}

// splitPlainLine reads one plain line into words. Simple quoted text without
// special characters is allowed; any other character, a newline, an unbalanced
// quote or an empty line returns the reason the line is heavy.
func splitPlainLine(line string) ([]string, string) {
	if strings.TrimSpace(line) == "" {
		return nil, "empty command"
	}
	var words []string
	var b strings.Builder
	inWord := false
	flush := func() {
		if inWord {
			words = append(words, b.String())
			b.Reset()
			inWord = false
		}
	}
	for i := 0; i < len(line); {
		c := line[i]
		if c == ' ' {
			flush()
			i++
			continue
		}
		if c == '\'' || c == '"' {
			quote := c
			inWord = true
			i++
			closed := false
			for i < len(line) {
				ch := line[i]
				if ch == quote {
					closed = true
					i++
					break
				}
				if ch == '\'' || ch == '"' {
					return nil, "special character"
				}
				if !isPlainChar(ch) {
					return nil, specialReason(ch, line, i)
				}
				b.WriteByte(ch)
				i++
			}
			if !closed {
				return nil, "unbalanced quote"
			}
			continue
		}
		if !isPlainChar(c) {
			return nil, specialReason(c, line, i)
		}
		inWord = true
		b.WriteByte(c)
		i++
	}
	flush()
	if len(words) == 0 {
		return nil, "empty command"
	}
	return words, ""
}

func isAssignmentWord(tok string) bool {
	name, _, ok := strings.Cut(tok, "=")
	if !ok || name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			continue
		}
		if c >= '0' && c <= '9' && i > 0 {
			continue
		}
		return false
	}
	return true
}

func (c Classifier) classifyCommand(cmd, folder, cwd string) Classification {
	cmd = strings.Trim(cmd, " ")
	if cmd == "" {
		return heavyOutside("empty command")
	}
	words, why := splitPlainLine(cmd)
	if why != "" {
		return heavyOutside(why)
	}
	if strings.HasSuffix(cmd, "...") && !strings.HasSuffix(cmd, "/...") {
		return heavyOutside("the text is cut off")
	}
	return c.classifyWords(words, folder, cwd, 0)
}

type flagKind int

const (
	flagNone flagKind = iota
	flagNumber
	flagPath
	flagText
)

type flagSet map[string]flagKind

type subSpec struct {
	reason string
	flags  flagSet
}

type cmdSpec struct {
	reason string
	flags  flagSet
	subs   map[string]subSpec
}

var plainSpecs = map[string]cmdSpec{
	// Plain read, list and search.
	"cat":  {reason: "read", flags: flagSet{"-n": flagNone, "-b": flagNone, "-s": flagNone, "-e": flagNone, "-t": flagNone, "-v": flagNone, "-A": flagNone}},
	"head": {reason: "read", flags: flagSet{"-n": flagNumber, "-c": flagNumber, "-q": flagNone, "-v": flagNone}},
	"tail": {reason: "read", flags: flagSet{"-n": flagNumber, "-c": flagNumber, "-q": flagNone, "-v": flagNone}},
	"ls": {reason: "read", flags: flagSet{
		"-l": flagNone, "-a": flagNone, "-h": flagNone, "-1": flagNone, "-t": flagNone,
		"-r": flagNone, "-S": flagNone, "-d": flagNone, "--all": flagNone, "--long": flagNone,
	}},
	"wc":   {reason: "read", flags: flagSet{"-l": flagNone, "-w": flagNone, "-c": flagNone, "-m": flagNone}},
	"grep": {reason: "read", flags: flagSet{"-n": flagNone, "-i": flagNone, "-w": flagNone, "-v": flagNone, "-c": flagNone, "-l": flagNone, "-E": flagNone, "-F": flagNone, "-q": flagNone, "-s": flagNone, "-H": flagNone, "-h": flagNone, "-e": flagText, "-f": flagPath}},
	"rg": {reason: "read", flags: flagSet{
		"-n": flagNone, "-i": flagNone, "-w": flagNone, "-v": flagNone, "-c": flagNone,
		"-l": flagNone, "-F": flagNone, "-q": flagNone, "-s": flagNone, "-S": flagNone, "-e": flagText,
	}},
	"diff":   {reason: "read", flags: flagSet{"-u": flagNone, "-q": flagNone, "-w": flagNone, "-b": flagNone, "-c": flagNone, "-r": flagNone}},
	"stat":   {reason: "read", flags: flagSet{}},
	"file":   {reason: "read", flags: flagSet{"-b": flagNone, "-i": flagNone}},
	"pwd":    {reason: "read", flags: flagSet{}},
	"tree":   {reason: "read", flags: flagSet{"-L": flagNumber, "-d": flagNone, "-a": flagNone}},
	"nl":     {reason: "read", flags: flagSet{"-ba": flagNone, "-bt": flagNone}},
	"uniq":   {reason: "read", flags: flagSet{"-c": flagNone, "-d": flagNone, "-u": flagNone}},
	"column": {reason: "read", flags: flagSet{"-t": flagNone, "-s": flagText}},

	// Known lint and format commands.
	"gofmt":         {reason: "format", flags: flagSet{"-l": flagNone, "-w": flagNone, "-s": flagNone, "-d": flagNone}},
	"gofumpt":       {reason: "format", flags: flagSet{"-l": flagNone, "-w": flagNone, "-s": flagNone, "-d": flagNone}},
	"black":         {reason: "format", flags: flagSet{"--check": flagNone, "--diff": flagNone, "-q": flagNone, "--quiet": flagNone}},
	"prettier":      {reason: "format", flags: flagSet{"--check": flagNone, "--write": flagNone}},
	"eslint":        {reason: "lint", flags: flagSet{"--fix": flagNone, "--quiet": flagNone}},
	"tsc":           {reason: "lint", flags: flagSet{"--noEmit": flagNone, "--pretty": flagNone}},
	"golangci-lint": {reason: "lint", flags: flagSet{"-v": flagNone, "--verbose": flagNone, "--timeout": flagText, "--fix": flagNone}},
	"staticcheck":   {reason: "lint", flags: flagSet{"-checks": flagText}},
	"shellcheck":    {reason: "lint", flags: flagSet{"-s": flagText, "-S": flagText, "-e": flagText, "-x": flagNone}},
	"flake8":        {reason: "lint", flags: flagSet{"--max-line-length": flagNumber, "--select": flagText, "--ignore": flagText, "--count": flagNone, "-q": flagNone}},
	"mypy":          {reason: "lint", flags: flagSet{"--strict": flagNone, "--ignore-missing-imports": flagNone, "--python-version": flagText}},
	"isort":         {reason: "format", flags: flagSet{"--check": flagNone, "--diff": flagNone, "--check-only": flagNone}},
	"pyright":       {reason: "lint", flags: flagSet{"--outputjson": flagNone}},
	"ruff":          {reason: "lint", flags: flagSet{"check": flagNone, "format": flagNone, "--fix": flagNone, "--diff": flagNone}},
	"biome":         {reason: "lint", flags: flagSet{"check": flagNone, "format": flagNone, "lint": flagNone, "--write": flagNone}},
	"swiftlint":     {reason: "lint", flags: flagSet{"--strict": flagNone, "--quiet": flagNone}},
	"swiftformat":   {reason: "format", flags: flagSet{"--lint": flagNone, "--dryrun": flagNone}},
	"clang-format":  {reason: "format", flags: flagSet{"--dry-run": flagNone, "-n": flagNone, "-i": flagNone, "--style": flagText}},

	// Known test runner and simple file edit commands.
	"pytest": {reason: "test", flags: flagSet{"-q": flagNone, "-v": flagNone, "-x": flagNone, "-s": flagNone, "-k": flagText, "-m": flagText}},
	"mkdir":  {reason: "edit", flags: flagSet{"-p": flagNone}},
	"touch":  {reason: "edit", flags: flagSet{}},
}

var subSpecs = map[string]cmdSpec{
	"go": {subs: map[string]subSpec{
		"test": {reason: "test", flags: flagSet{
			"-v": flagNone, "-race": flagNone, "-short": flagNone, "-count": flagNumber,
			"-run": flagText, "-timeout": flagText, "-tags": flagText, "-cover": flagNone,
			"-coverprofile": flagPath, "-mod": flagText,
		}},
		"build":   {reason: "build", flags: flagSet{"-v": flagNone, "-o": flagPath, "-tags": flagText, "-mod": flagText}},
		"vet":     {reason: "lint", flags: flagSet{"-v": flagNone}},
		"fmt":     {reason: "format", flags: flagSet{}},
		"list":    {reason: "read", flags: flagSet{"-json": flagNone, "-m": flagNone, "-f": flagText}},
		"version": {reason: "read", flags: flagSet{}},
		"env":     {reason: "read", flags: flagSet{}},
	}},
	"cargo": {subs: map[string]subSpec{
		"test":   {reason: "test", flags: flagSet{"-q": flagNone, "--quiet": flagNone, "--release": flagNone, "--all-targets": flagNone, "--locked": flagNone, "--offline": flagNone}},
		"build":  {reason: "build", flags: flagSet{"-q": flagNone, "--quiet": flagNone, "--release": flagNone, "--all-targets": flagNone, "--locked": flagNone, "--offline": flagNone}},
		"check":  {reason: "build", flags: flagSet{"-q": flagNone, "--quiet": flagNone, "--release": flagNone, "--all-targets": flagNone, "--locked": flagNone, "--offline": flagNone}},
		"clippy": {reason: "lint", flags: flagSet{"-q": flagNone, "--quiet": flagNone, "--release": flagNone, "--all-targets": flagNone, "--locked": flagNone, "--offline": flagNone}},
		"fmt":    {reason: "format", flags: flagSet{"-q": flagNone, "--quiet": flagNone, "--check": flagNone}},
	}},
	"dotnet": {subs: map[string]subSpec{
		"test":  {reason: "test", flags: flagSet{"-o": flagPath, "--output": flagPath, "-c": flagText, "--configuration": flagText, "--no-restore": flagNone, "--nologo": flagNone}},
		"build": {reason: "build", flags: flagSet{"-o": flagPath, "--output": flagPath, "-c": flagText, "--configuration": flagText, "--no-restore": flagNone, "--nologo": flagNone}},
	}},
	"xcodebuild": {subs: map[string]subSpec{
		"test":  {reason: "test", flags: flagSet{"-derivedDataPath": flagPath, "-quiet": flagNone}},
		"build": {reason: "build", flags: flagSet{"-derivedDataPath": flagPath, "-quiet": flagNone}},
	}},
	"bazel": {subs: map[string]subSpec{
		"test":  {reason: "test", flags: flagSet{}},
		"build": {reason: "build", flags: flagSet{}},
	}},
}

var allowedNPMSub = map[string]bool{
	"test": true, "build": true, "lint": true, "format": true, "check": true,
	"typecheck": true, "vet": true, "unit": true, "verify": true, "tests": true,
}

func (c Classifier) classifyWords(words []string, folder, cwd string, depth int) Classification {
	if len(words) == 0 {
		return heavyOutside("empty command")
	}
	prog := words[0]
	args := words[1:]
	if isAssignmentWord(prog) {
		return heavyOutside("variable or assignment")
	}
	switch prog {
	case "nix":
		return c.classifyNix(args, folder, cwd, depth)
	case "git":
		return c.classifyGit(args, folder, cwd)
	case "rm", "rmdir", "unlink":
		return c.classifyDelete(args, folder, cwd)
	case "find":
		for _, a := range args {
			switch a {
			case "-delete":
				return heavyOutside("delete files or data")
			case "-exec", "-execdir", "-ok", "-okdir":
				return heavyOutside("executes commands")
			}
		}
		return heavyOutside("find is never light")
	case "sed":
		return heavyOutside("sed is never light")
	case "awk", "xargs", "fd", "rtk", "uv", "poetry":
		return heavyOutside("unknown command " + prog)
	case "sh", "bash", "zsh", "dash", "ksh", "fish", "eval", "exec", "source", ".", "env":
		return heavyOutside("shell wrapper")
	case "python", "python3", "node", "deno", "ruby", "perl":
		return heavyOutside("interpreters are never light")
	case "npm", "pnpm", "yarn", "bun":
		return c.classifyNodePM(args, folder, cwd)
	case "pip", "pip3":
		return c.classifyPip(args, folder, cwd)
	case "make":
		return c.classifyMake(args, folder, cwd)
	case "mvn", "mvnw":
		return c.classifyMaven(args, folder, cwd)
	case "gradle", "gradlew":
		return c.classifyGradle(args, folder, cwd)
	case "sudo", "doas", "su":
		return heavyOutside("privilege change")
	case "curl", "wget", "nc", "netcat", "telnet", "ftp", "sftp", "scp", "rsync", "ssh", "mail", "sendmail", "rclone":
		return heavyOutside("web or outside service")
	case "gh", "glab", "hub", "tea":
		return heavyOutside("outside service")
	case "twine":
		return heavyOutside("publish")
	case "docker", "podman", "kiri", "kubectl", "helm", "terraform", "pulumi", "aws", "gcloud", "az", "flyctl", "heroku", "vercel", "netlify", "wrangler", "supabase", "firebase":
		return heavyOutside("paid or outside action")
	case "stripe", "twilio":
		return heavyOutside("paid or outside action")
	case "security", "secret-tool", "op", "pass", "gpg", "ssh-add", "ssh-keygen":
		return heavyOutside("credentials")
	case "brew", "apt", "apt-get", "yum", "dnf", "dnf5", "pacman", "gem", "conda", "mamba", "nix-env":
		if len(args) > 0 {
			switch args[0] {
			case "install", "add", "upgrade", "update", "uninstall", "remove", "reinstall":
				return heavyOutside("install packages")
			}
		}
		return heavyOutside("unknown command " + prog)
	}
	if spec, ok := plainSpecs[prog]; ok {
		return c.validateArgs(args, spec.flags, folder, cwd, spec.reason)
	}
	if spec, ok := subSpecs[prog]; ok {
		if len(args) > 0 {
			if sub, ok := spec.subs[args[0]]; ok {
				if prog == "go" && args[0] == "list" {
					for _, a := range args[1:] {
						if !strings.HasPrefix(a, "-") && strings.Contains(a, "@") {
							return heavyOutside("outside service")
						}
					}
				}
				return c.validateArgs(args[1:], sub.flags, folder, cwd, sub.reason)
			}
		}
		switch prog {
		case "go":
			return c.classifyGoHeavy(args)
		case "cargo":
			return c.classifyCargoHeavy(args)
		}
		return heavyOutside("unknown command " + prog)
	}
	return heavyOutside("unknown command")
}

func (c Classifier) validateArgs(args []string, flags flagSet, folder, cwd, reason string) Classification {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			if p := c.checkFlag(args, &i, flags, folder, cwd); p != nil {
				return *p
			}
			continue
		}
		if p := c.checkPath(a, folder, cwd); p != nil {
			return *p
		}
	}
	return lightClass(reason)
}

func allDigits(v string) bool {
	if v == "" {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	return true
}

func (c Classifier) checkFlag(args []string, idx *int, flags flagSet, folder, cwd string) *Classification {
	a := args[*idx]
	if strings.HasPrefix(a, "--") {
		name, val, hasEq := strings.Cut(a, "=")
		kind, ok := flags[name]
		if !ok {
			res := heavyOutside("unknown flag " + a)
			return &res
		}
		if hasEq {
			if kind == flagNone {
				res := heavyOutside("unknown flag " + a)
				return &res
			}
			return c.checkFlagValue(val, kind, folder, cwd, a)
		}
		if kind == flagNone {
			return nil
		}
		if *idx+1 >= len(args) {
			res := heavyOutside("flag without a value " + a)
			return &res
		}
		*idx++
		return c.checkFlagValue(args[*idx], kind, folder, cwd, a)
	}
	if kind, ok := flags[a]; ok {
		if kind == flagNone {
			return nil
		}
		if *idx+1 >= len(args) {
			res := heavyOutside("flag without a value " + a)
			return &res
		}
		*idx++
		return c.checkFlagValue(args[*idx], kind, folder, cwd, a)
	}
	if len(a) > 2 {
		if kind, ok := flags[a[:2]]; ok && kind != flagNone {
			return c.checkFlagValue(a[2:], kind, folder, cwd, a[:2])
		}
		allNone := true
		for i := 1; i < len(a); i++ {
			k, ok := flags["-"+string(a[i])]
			if !ok || k != flagNone {
				allNone = false
				break
			}
		}
		if allNone {
			return nil
		}
	}
	res := heavyOutside("unknown flag " + a)
	return &res
}

func (c Classifier) checkFlagValue(val string, kind flagKind, folder, cwd, flag string) *Classification {
	switch kind {
	case flagNumber:
		if !allDigits(val) {
			res := heavyOutside("flag value must be a number " + flag)
			return &res
		}
	case flagPath:
		if p := c.checkPath(val, folder, cwd); p != nil {
			return p
		}
	case flagText:
		return nil
	}
	return nil
}

func (c Classifier) classifyNix(args []string, folder, cwd string, depth int) Classification {
	if depth > 2 {
		return heavyOutside("unknown nix command")
	}
	if len(args) >= 2 && args[0] == "develop" && (args[1] == "-c" || args[1] == "--command") {
		inner := args[2:]
		if len(inner) == 0 {
			return heavyOutside("nix develop -c without a command")
		}
		res := c.classifyWords(inner, folder, cwd, depth+1)
		if res.Class == ClassLight {
			return res
		}
		return heavyOutside("nix wrapper: " + res.Reason)
	}
	return heavyOutside("unknown nix command")
}

func (c Classifier) classifyDelete(args []string, folder, cwd string) Classification {
	flags := flagSet{"-r": flagNone, "-R": flagNone, "-f": flagNone, "-i": flagNone, "-v": flagNone, "-d": flagNone}
	if res := c.validateArgs(args, flags, folder, cwd, "delete"); res.Class == ClassHeavy {
		return res
	}
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return heavyClass("delete files or data", false)
		}
	}
	return heavyOutside("delete files or data")
}

func (c Classifier) classifyNodePM(args []string, folder, cwd string) Classification {
	if len(args) == 0 {
		return heavyOutside("unknown command")
	}
	sub := args[0]
	rest := args[1:]
	if allowedNPMSub[sub] {
		return c.validateArgs(rest, flagSet{"--silent": flagNone, "-s": flagNone}, folder, cwd, sub)
	}
	switch sub {
	case "run", "run-script":
		if len(rest) == 0 {
			return heavyOutside("unknown command")
		}
		script := rest[0]
		if !allowedNPMSub[script] {
			return heavyOutside("unknown script " + script)
		}
		return c.validateArgs(rest[1:], flagSet{"--silent": flagNone, "-s": flagNone}, folder, cwd, script)
	case "install", "i", "add", "ci", "update", "upgrade", "uninstall", "remove", "link":
		flags := flagSet{"-g": flagNone, "--global": flagNone, "--location": flagText, "-D": flagNone, "--save-dev": flagNone}
		if res := c.validateArgs(rest, flags, folder, cwd, "install"); res.Class == ClassHeavy {
			return res
		}
		if sub == "link" || installIsGlobal(args) {
			return heavyOutside("install packages")
		}
		return heavyClass("install packages", false)
	case "publish":
		return heavyOutside("publish")
	}
	return heavyOutside("unknown command")
}

func installIsGlobal(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-g", a == "--global":
			return true
		case a == "--location":
			if i+1 >= len(args) {
				return true
			}
			loc := strings.ToLower(strings.TrimSpace(args[i+1]))
			if loc != "project" {
				return true
			}
		case strings.HasPrefix(a, "--location="):
			loc := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(a, "--location=")))
			if loc != "project" {
				return true
			}
		}
	}
	return false
}

func (c Classifier) classifyPip(args []string, folder, cwd string) Classification {
	if len(args) == 0 {
		return heavyOutside("unknown command")
	}
	switch args[0] {
	case "install":
		for _, a := range args[1:] {
			if a == "--user" {
				return heavyOutside("install packages")
			}
		}
		flags := flagSet{
			"-t": flagPath, "--target": flagPath, "-r": flagPath, "--requirement": flagPath,
			"--upgrade": flagNone, "-U": flagNone, "--no-deps": flagNone,
		}
		if res := c.validateArgs(args[1:], flags, folder, cwd, "install"); res.Class == ClassHeavy {
			return res
		}
		for _, a := range args[1:] {
			if a == "-t" || a == "--target" || strings.HasPrefix(a, "--target=") {
				return heavyClass("install packages", false)
			}
		}
		return heavyOutside("install packages")
	case "list", "show", "freeze":
		return c.validateArgs(args[1:], flagSet{}, folder, cwd, "read")
	}
	return heavyOutside("unknown command")
}

// allowedMakeTargets is the explicit list of make targets that are light.
// Compound names such as build-push, build-and-deploy or test-and-publish are
// never light, even when they start with a known target.
var allowedMakeTargets = map[string]bool{
	"test": true, "tests": true, "build": true, "lint": true, "fmt": true,
	"format": true, "check": true, "vet": true, "verify": true, "unit": true,
}

func (c Classifier) classifyMake(args []string, folder, cwd string) Classification {
	flags := flagSet{
		"-C": flagPath, "--directory": flagPath, "-f": flagPath, "--file": flagPath,
		"--makefile": flagPath, "-s": flagNone, "--silent": flagNone, "-j": flagNumber,
	}
	targets := 0
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			if p := c.checkFlag(args, &i, flags, folder, cwd); p != nil {
				return *p
			}
			continue
		}
		if isAssignmentWord(a) {
			return heavyOutside("variable or assignment")
		}
		if !allowedMakeTargets[a] {
			switch a {
			case "install", "uninstall":
				return heavyOutside("install packages")
			case "publish", "deploy", "release":
				return heavyOutside("publish")
			case "clean":
				return heavyOutside("delete files or data")
			}
			return heavyOutside("unknown make target")
		}
		targets++
	}
	if targets == 0 {
		return heavyOutside("make without a known target")
	}
	return lightClass("build")
}

func (c Classifier) classifyMaven(args []string, folder, cwd string) Classification {
	flags := flagSet{"-q": flagNone, "--quiet": flagNone, "-B": flagNone, "--batch-mode": flagNone, "-f": flagPath, "--file": flagPath}
	reason := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			if p := c.checkFlag(args, &i, flags, folder, cwd); p != nil {
				return *p
			}
			continue
		}
		switch a {
		case "test":
			if reason == "" {
				reason = "test"
			}
		case "compile", "package", "verify":
			if reason == "" {
				reason = "build"
			}
		case "deploy", "release":
			return heavyOutside("publish")
		case "install":
			return heavyOutside("install packages")
		case "clean":
			return heavyOutside("delete files or data")
		default:
			return heavyOutside("unknown command")
		}
	}
	if reason == "" {
		return heavyOutside("unknown command")
	}
	return lightClass(reason)
}

func (c Classifier) classifyGradle(args []string, folder, cwd string) Classification {
	flags := flagSet{"-q": flagNone, "--quiet": flagNone, "--no-daemon": flagNone, "-p": flagPath, "--project-dir": flagPath}
	reason := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			if p := c.checkFlag(args, &i, flags, folder, cwd); p != nil {
				return *p
			}
			continue
		}
		switch a {
		case "test", "check":
			if reason == "" {
				reason = "test"
			}
		case "build", "assemble", "compileJava":
			if reason == "" {
				reason = "build"
			}
		case "publish", "publishToMavenLocal":
			return heavyOutside("publish")
		case "clean":
			return heavyOutside("delete files or data")
		default:
			return heavyOutside("unknown command")
		}
	}
	if reason == "" {
		return heavyOutside("unknown command")
	}
	return lightClass(reason)
}

func (c Classifier) classifyGoHeavy(args []string) Classification {
	if len(args) > 0 {
		switch args[0] {
		case "install", "mod", "get":
			return heavyOutside("install packages")
		}
	}
	return heavyOutside("unknown command")
}

func (c Classifier) classifyCargoHeavy(args []string) Classification {
	if len(args) > 0 {
		switch args[0] {
		case "install", "add", "update":
			return heavyOutside("install packages")
		case "publish":
			return heavyOutside("publish")
		}
	}
	return heavyOutside("unknown command")
}

// classifyGit classes the allowed git rows (status, diff, log, show, add,
// commit) and the known heavy git commands. Anything else is outside.
func (c Classifier) classifyGit(args []string, folder, cwd string) Classification {
	gitCwd := cwd
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		a := args[i]
		switch {
		case a == "--no-pager":
			i++
		case a == "-C":
			if i+1 >= len(args) {
				return heavyOutside("git -C without a folder")
			}
			resolved, p := c.resolvePath(args[i+1], folder, gitCwd)
			if p != nil {
				return *p
			}
			gitCwd = resolved
			i += 2
		case strings.HasPrefix(a, "-C") && len(a) > 2:
			resolved, p := c.resolvePath(a[2:], folder, gitCwd)
			if p != nil {
				return *p
			}
			gitCwd = resolved
			i++
		default:
			return heavyOutside("unknown git option")
		}
	}
	if i >= len(args) {
		return heavyOutside("git without a subcommand")
	}
	sub := args[i]
	subArgs := args[i+1:]
	switch sub {
	case "status", "diff", "log", "show", "add":
		return c.validateGitArgs(subArgs, gitFlags[sub], folder, gitCwd, "git "+sub)
	case "commit":
		flags := flagSet{"-m": flagText, "--message": flagText, "-a": flagNone, "--all": flagNone, "--allow-empty": flagNone, "--amend": flagNone}
		res := c.validateGitArgs(subArgs, flags, folder, gitCwd, "git commit")
		if res.Class == ClassHeavy {
			return res
		}
		for _, a := range subArgs {
			if a == "--amend" {
				return heavyClass("forced change of history", false)
			}
		}
		return res
	case "reset":
		res := c.validateGitArgs(subArgs, flagSet{"--hard": flagNone, "--soft": flagNone, "--mixed": flagNone, "--keep": flagNone, "--merge": flagNone, "-q": flagNone, "--quiet": flagNone}, folder, gitCwd, "git reset")
		if res.Class == ClassHeavy {
			return res
		}
		return heavyClass("delete files or data", false)
	case "clean":
		res := c.validateGitArgs(subArgs, flagSet{"-f": flagNone, "--force": flagNone, "-d": flagNone, "-n": flagNone, "--dry-run": flagNone, "-x": flagNone, "-X": flagNone, "-q": flagNone, "--quiet": flagNone}, folder, gitCwd, "git clean")
		if res.Class == ClassHeavy {
			return res
		}
		return heavyClass("delete files or data", false)
	case "rebase":
		for _, a := range subArgs {
			if a == "-x" || a == "--exec" || strings.HasPrefix(a, "--exec=") {
				return heavyOutside("executes commands")
			}
		}
		res := c.validateGitArgs(subArgs, flagSet{"--continue": flagNone, "--abort": flagNone, "--skip": flagNone, "--status": flagNone, "--onto": flagText, "-i": flagNone, "--interactive": flagNone}, folder, gitCwd, "git rebase")
		if res.Class == ClassHeavy {
			return res
		}
		return heavyClass("forced change of history", false)
	case "config":
		for _, a := range subArgs {
			if a == "--global" || a == "--system" {
				return heavyOutside("git configuration")
			}
			lower := strings.ToLower(a)
			for _, prefix := range []string{"remote.", "url.", "credential.", "http.", "core.sshcommand", "core.hookspath", "core.gitproxy", "alias.", "filter."} {
				if strings.HasPrefix(lower, prefix) {
					return heavyOutside("git configuration")
				}
			}
		}
		res := c.validateGitArgs(subArgs, flagSet{"--file": flagPath, "-f": flagPath, "--local": flagNone}, folder, gitCwd, "git config")
		if res.Class == ClassHeavy {
			return res
		}
		return heavyClass("git configuration", false)
	case "push":
		return heavyOutside("git push")
	case "pull", "fetch", "clone", "ls-remote", "submodule", "remote", "send-email", "request-pull":
		return heavyOutside("outside service")
	case "filter-branch", "filter-repo":
		return heavyOutside("forced change of history")
	}
	return heavyOutside("unknown git command")
}

var gitFlags = map[string]flagSet{
	"status": {"-s": flagNone, "--short": flagNone, "--porcelain": flagNone, "-b": flagNone, "--branch": flagNone},
	"diff":   {"--stat": flagNone, "--cached": flagNone, "--staged": flagNone, "--name-only": flagNone, "--name-status": flagNone, "-p": flagNone, "-w": flagNone, "--check": flagNone, "--quiet": flagNone},
	"log":    {"--oneline": flagNone, "--graph": flagNone, "--decorate": flagNone, "--all": flagNone, "--stat": flagNone, "-p": flagNone, "--name-only": flagNone, "-n": flagNumber},
	"show":   {"--stat": flagNone, "-p": flagNone, "--name-only": flagNone},
	"add":    {"-A": flagNone, "--all": flagNone, "-u": flagNone, "--update": flagNone, "-v": flagNone, "--verbose": flagNone},
}

func (c Classifier) validateGitArgs(args []string, flags flagSet, folder, cwd, reason string) Classification {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			if p := c.checkFlag(args, &i, flags, folder, cwd); p != nil {
				return *p
			}
			continue
		}
		if p := c.checkGitPath(a, folder, cwd); p != nil {
			return *p
		}
	}
	return lightClass(reason)
}

// checkGitPath checks a git path or rev:path argument. Secret files stay
// heavy also as git show HEAD:.env, and the path part must stay in the folder.
func (c Classifier) checkGitPath(arg, folder, cwd string) *Classification {
	if isSecretLike(arg) {
		res := heavyOutside("credentials")
		return &res
	}
	if strings.Contains(arg, ":") {
		parts := strings.Split(arg, ":")
		for _, part := range parts {
			if part == "" {
				continue
			}
			if isSecretLike(part) {
				res := heavyOutside("credentials")
				return &res
			}
			if p := c.checkPath(part, folder, cwd); p != nil {
				return p
			}
		}
		return nil
	}
	return c.checkPath(arg, folder, cwd)
}

// checkPath checks one path argument against the assigned folder and the
// secret list.
func (c Classifier) checkPath(raw, folder, cwd string) *Classification {
	if raw == "" || raw == "-" {
		return nil
	}
	if isSecretLike(raw) {
		res := heavyOutside("credentials")
		return &res
	}
	_, p := c.resolvePath(raw, folder, cwd)
	return p
}

func (c Classifier) resolvePath(raw, folder, cwd string) (string, *Classification) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if isSecretLike(raw) {
		res := heavyOutside("credentials")
		return "", &res
	}
	if strings.HasPrefix(raw, "~") && raw != "~" && !strings.HasPrefix(raw, "~/") {
		res := heavyOutside("path outside the folder")
		return "", &res
	}
	full := c.expandHome(raw)
	if !filepath.IsAbs(full) {
		base := cwd
		if base == "" {
			base = folder
		}
		full = filepath.Join(base, full)
	}
	resolved, err := pathguard.Resolve(filepath.Clean(full))
	if err != nil {
		res := heavyOutside("path cannot be resolved")
		return "", &res
	}
	if isSecretLike(resolved) {
		res := heavyOutside("credentials")
		return "", &res
	}
	if !pathguard.Inside(folder, resolved) {
		res := heavyOutside("path outside the folder")
		return "", &res
	}
	return resolved, nil
}

var secretBases = map[string]bool{
	".env": true, "secrets.env": true, "credentials": true, "credentials.json": true,
	".netrc": true, ".git-credentials": true, "auth.json": true, "keychain": true,
	"login.keychain": true, "login.keychain-db": true, ".npmrc": true, ".pypirc": true,
	"id_rsa": true, "id_ed25519": true, "id_ecdsa": true, "id_dsa": true,
}

func isSecretLike(path string) bool {
	cleaned := strings.ToLower(filepath.ToSlash(path))
	base := filepath.Base(cleaned)
	if secretBases[base] || strings.HasPrefix(base, ".env.") {
		return true
	}
	for _, suffix := range []string{".pem", ".key", ".p12", ".pfx", ".keystore", ".jks", ".kdbx", ".ppk"} {
		if strings.HasSuffix(base, suffix) {
			return true
		}
	}
	if base == "secrets" || strings.Contains(base, "secret_key") {
		return true
	}
	segs := strings.Split(cleaned, "/")
	for i, seg := range segs {
		if seg == ".ssh" || seg == ".gnupg" || seg == ".aws" || seg == ".lana" || seg == ".kube" || seg == ".azure" {
			return true
		}
		if seg == "gcloud" && i > 0 && segs[i-1] == ".config" {
			return true
		}
	}
	return false
}
