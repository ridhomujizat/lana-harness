package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// terminfoSource is the xterm-256color-sixel entry, xterm-256color with sixel
// graphics, that tic compiles.
const terminfoSource = "xterm-256color-sixel|xterm-256color with sixel graphics,\n\tuse=xterm-256color,\n"

// terminfoEntryNames are where tic writes the entry under the terminfo
// directory: 78 on macOS and x on Linux.
var terminfoEntryNames = []string{
	filepath.Join("78", "xterm-256color-sixel"),
	filepath.Join("x", "xterm-256color-sixel"),
}

type terminfoResult struct {
	dir string
	ok  bool
}

var (
	terminfoMu    sync.Mutex
	terminfoCache = map[string]terminfoResult{}
)

// ensureTerminfo compiles the xterm-256color-sixel entry into <home>/terminfo
// and returns that directory, or "", false when it cannot be compiled. The
// result is cached per home, so tic runs at most once per core process and
// concurrent callers share it.
func ensureTerminfo(home string) (string, bool) {
	if home == "" {
		return "", false
	}
	terminfoMu.Lock()
	defer terminfoMu.Unlock()
	if r, found := terminfoCache[home]; found {
		return r.dir, r.ok
	}
	r := compileTerminfo(home)
	terminfoCache[home] = r
	return r.dir, r.ok
}

// compileTerminfo builds the entry in the home's terminfo directory and reports
// whether it landed.
func compileTerminfo(home string) terminfoResult {
	dir := filepath.Join(home, "terminfo")
	for _, name := range terminfoEntryNames {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return terminfoResult{dir: dir, ok: true}
		}
	}
	tic, err := exec.LookPath("tic")
	if err != nil {
		logf("terminfo: tic not found: %v", err)
		return terminfoResult{}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		logf("terminfo: %v", err)
		return terminfoResult{}
	}
	tmp, err := os.MkdirTemp("", "workbench-terminfo-")
	if err != nil {
		logf("terminfo: %v", err)
		return terminfoResult{}
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	src := filepath.Join(tmp, "xterm-256color-sixel.ti")
	if err := os.WriteFile(src, []byte(terminfoSource), 0o600); err != nil {
		logf("terminfo: %v", err)
		return terminfoResult{}
	}
	if out, err := exec.Command(tic, "-x", "-o", dir, src).CombinedOutput(); err != nil {
		logf("terminfo: tic: %v: %s", err, strings.TrimSpace(string(out)))
		return terminfoResult{}
	}
	for _, name := range terminfoEntryNames {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return terminfoResult{dir: dir, ok: true}
		}
	}
	logf("terminfo: tic produced no xterm-256color-sixel entry in %s", dir)
	return terminfoResult{}
}

// codexTermEnv appends the TERM and TERMINFO_DIRS entries that tell Codex it can
// draw sixel images, when the core's terminfo entry is available. An env that
// already sets TERM is left alone.
func codexTermEnv(home string, env []string) []string {
	if envSetsKey(env, "TERM") {
		return env
	}
	dir, ok := ensureTerminfo(home)
	if !ok {
		return env
	}
	out := append([]string(nil), env...)
	return append(out,
		"TERM=xterm-256color-sixel",
		"TERMINFO_DIRS="+dir+":"+os.Getenv("TERMINFO_DIRS"),
	)
}

// envSetsKey reports whether env holds any entry for key, whatever its value.
func envSetsKey(env []string, key string) bool {
	for _, kv := range env {
		if strings.HasPrefix(kv, key+"=") {
			return true
		}
	}
	return false
}
