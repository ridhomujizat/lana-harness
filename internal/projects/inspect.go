package projects

import (
	"os"
	"path/filepath"
	"strings"
)

// FolderInfo is the state of a project folder for the UI.
type FolderInfo struct {
	Exists    bool   `json:"exists"`
	Git       bool   `json:"git"`
	GitRoot   string `json:"git_root,omitempty"` // repo root (may equal Folder)
	Branch    string `json:"branch,omitempty"`
	Head      string `json:"head,omitempty"` // short sha
	AgentsMD  bool   `json:"agents_md"`
	ProjectMD bool   `json:"project_md"`
	ClaudeMD  bool   `json:"claude_md"`
}

// Inspect reports whether folder exists, is in a git repository (walking up to
// the nearest .git directory or worktree .git file), its branch and short HEAD
// commit, and which context files sit directly in the folder. It reads files
// only; it runs no git binary and does no network I/O.
func Inspect(folder string) FolderInfo {
	if folder == "" {
		return FolderInfo{}
	}
	folder = filepath.Clean(folder)
	info, err := os.Stat(folder)
	if err != nil || !info.IsDir() {
		return FolderInfo{}
	}

	out := FolderInfo{
		Exists:    true,
		AgentsMD:  fileExists(filepath.Join(folder, "AGENTS.md")),
		ProjectMD: fileExists(filepath.Join(folder, "PROJECT.md")),
		ClaudeMD:  fileExists(filepath.Join(folder, "CLAUDE.md")),
	}

	root, gitDir, ok := findGit(folder)
	if !ok {
		return out
	}
	out.Git = true
	out.GitRoot = root
	out.Branch, out.Head = headInfo(gitDir)
	return out
}

// fileExists reports whether path is an existing regular file, following
// symlinks.
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// findGit walks up from folder to the nearest .git. A .git directory is a
// repository root with that directory as its git dir; a .git file holding
// "gitdir: <path>" is a worktree pointing at its git dir.
func findGit(folder string) (root, gitDir string, ok bool) {
	dir := folder
	for {
		marker := filepath.Join(dir, ".git")
		info, err := os.Stat(marker)
		if err == nil {
			switch {
			case info.IsDir():
				return dir, marker, true
			case info.Mode().IsRegular():
				if gd, valid := readGitFile(marker, dir); valid {
					return dir, gd, true
				}
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", false
		}
		dir = parent
	}
}

// readGitFile parses a worktree .git file. A relative gitdir is resolved
// against the directory that holds the file.
func readGitFile(path, owner string) (string, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	line, _, _ := strings.Cut(string(data), "\n")
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:")
	if !ok {
		return "", false
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return "", false
	}
	if !filepath.IsAbs(rest) {
		rest = filepath.Join(owner, rest)
	}
	return filepath.Clean(rest), true
}

// headInfo reads HEAD from gitDir and returns the branch ("" when detached)
// and the first 7 characters of the commit ("" when it cannot be resolved).
func headInfo(gitDir string) (branch, head string) {
	data, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", ""
	}
	line := strings.TrimSpace(string(data))
	if ref, ok := strings.CutPrefix(line, "ref:"); ok {
		ref = strings.TrimSpace(ref)
		if name, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			branch = name
		}
		return branch, shortSHA(resolveRef(gitDir, ref))
	}
	return "", shortSHA(line)
}

// resolveRef reads ref (for example refs/heads/main) from the loose ref files
// or packed-refs, checking both the worktree git dir and its common dir.
func resolveRef(gitDir, ref string) string {
	if !strings.HasPrefix(ref, "refs/") {
		return ""
	}
	dirs := refDirs(gitDir)
	for _, dir := range dirs {
		if sha := readSHA(filepath.Join(dir, filepath.FromSlash(ref))); sha != "" {
			return sha
		}
	}
	for _, dir := range dirs {
		if sha := packedRef(filepath.Join(dir, "packed-refs"), ref); sha != "" {
			return sha
		}
	}
	return ""
}

// refDirs returns gitDir and, when a worktree has a separate common dir, the
// common dir too.
func refDirs(gitDir string) []string {
	common := commonDir(gitDir)
	if common == "" || common == gitDir {
		return []string{gitDir}
	}
	return []string{gitDir, common}
}

// commonDir resolves the commondir file a worktree git dir may hold; it
// returns gitDir when there is none.
func commonDir(gitDir string) string {
	data, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return gitDir
	}
	rel := strings.TrimSpace(string(data))
	if rel == "" {
		return gitDir
	}
	if !filepath.IsAbs(rel) {
		rel = filepath.Join(gitDir, rel)
	}
	return filepath.Clean(rel)
}

// readSHA reads a loose ref file and returns its commit hash.
func readSHA(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return firstField(string(data))
}

// packedRef scans packed-refs for ref and returns its commit hash.
func packedRef(path, ref string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "^") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] == ref {
			return fields[0]
		}
	}
	return ""
}

// firstField returns the first whitespace-separated field of s.
func firstField(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// shortSHA returns the first 7 characters of a commit hash, or "" when empty.
func shortSHA(sha string) string {
	sha = firstField(sha)
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
