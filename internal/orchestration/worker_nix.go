package orchestration

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Evaluate only the list of installed tools inside the worker sandbox. Running
// a project's shellHook in the daemon would give it the owner's permissions.
func (a *BuiltinCLIAdapter) workerNix(ctx context.Context, req ExecutionRequest) []string {
	if req.Role != RoleWorker || req.Scope.Kind != ScopeProject || !a.skipsPermissions(req.Role) || !hasSandbox() || req.WorktreePath == "" {
		return nil
	}
	for _, name := range []string{"flake.nix", "flake.lock"} {
		info, err := os.Lstat(filepath.Join(req.WorktreePath, name))
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
	}
	system := map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[runtime.GOARCH]
	if system == "" {
		return nil
	}
	nix, err := exec.LookPath("nix")
	if err != nil {
		nix = "/nix/var/nix/profiles/default/bin/nix"
	}
	cache, err := os.MkdirTemp("", "lana-nix-")
	if err != nil {
		return nil
	}
	defer func() { _ = os.RemoveAll(cache) }()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	bin, args, err := a.sandboxCommand(ctx, req, nix, []string{
		"eval", "--offline", "--no-write-lock-file", "--option", "allow-import-from-derivation", "false",
		"--json", "path:.#devShells." + system + "-" + runtime.GOOS + ".default",
		"--apply", "s: map toString ((s.nativeBuildInputs or []) ++ (s.buildInputs or []))",
	})
	if err != nil {
		return nil
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = req.WorktreePath
	cmd.Env = append(cmd.Environ(), "XDG_CACHE_HOME="+cache)
	out, err := cmd.Output()
	var paths []string
	if err != nil || json.Unmarshal(out, &paths) != nil {
		return nil
	}
	return devToolPaths(paths)
}

func devToolPaths(paths []string) []string {
	var dirs []string
	for _, p := range paths {
		if filepath.Dir(p) != "/nix/store" || filepath.Clean(p) != p || strings.ContainsAny(p, ":\n\r") {
			continue
		}
		if st, err := os.Stat(filepath.Join(p, "bin")); err == nil && st.IsDir() {
			dirs = append(dirs, filepath.Join(p, "bin"))
		}
	}
	if len(dirs) == 0 {
		return nil
	}
	return []string{"PATH=" + strings.Join(dirs, ":") + ":" + os.Getenv("PATH")}
}
