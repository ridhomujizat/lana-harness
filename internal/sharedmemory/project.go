package sharedmemory

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/secretlike"
	"github.com/ridhomujizat/lana-harness/internal/webfiles"
)

// A named project owns one catalog across explicitly bound workspaces.
// Directory without an ID is a read-only external catalog.
type Project struct {
	ID         string   `json:"id,omitempty"`
	Workspaces []string `json:"workspaces"`
	Worktrees  bool     `json:"worktrees,omitempty"`
	// Subfolders also accepts any folder inside a bound workspace.
	Subfolders bool `json:"subfolders,omitempty"`
	// Imports lists note folders that Sync copies into this catalog.
	Imports   []string `json:"imports,omitempty"`
	Directory string   `json:"directory,omitempty"`
	Readers   []string `json:"readers"`
	Writers   []string `json:"writers,omitempty"`
}

// Client identity and workspace come from the host, never tool arguments.
type Client struct{ Home, Workspace, Reader string }

const Owner = "local-owner"

var ErrUnbound = errors.New("no shared memory for this workspace and reader")

// ExternalClient reports whether name is a supported external agent client.
func ExternalClient(name string) bool {
	switch name {
	case "claude", "codex", "agy", "cmd", "omp", "cursor", "dsh":
		return true
	}
	return false
}

func ValidReader(r string) bool {
	return ExternalClient(r) || (strings.HasPrefix(r, "lana:") && agenthome.ValidName(strings.TrimPrefix(r, "lana:")))
}

func projects(home string) ([]Project, error) {
	if !filepath.IsAbs(home) {
		return nil, ErrUnbound
	}
	raw, err := os.ReadFile(filepath.Join(home, "shared-memory.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ps []Project
	if err := json.Unmarshal(raw, &ps); err != nil {
		return nil, err
	}
	return ps, nil
}

// Serialize init, imports and edits across CLI and MCP processes. Readers
// use snapshots of individual files replaced by atomic rename.
func lock(home string) (func(), error) {
	if !filepath.IsAbs(home) {
		return nil, ErrUnbound
	}
	dir := filepath.Join(home, "shared-memory")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

func (p Project) CanWrite(reader string) bool {
	return p.ID != "" && (reader == Owner || slices.Contains(p.Writers, reader))
}

// matchDepth returns the length of the deepest bound workspace root matching
// cwd, so Resolve can prefer the most specific project.
func (p Project) matchDepth(cwd string) (int, bool) {
	best := -1
	for _, ws := range p.Workspaces {
		if !filepath.IsAbs(ws) {
			continue
		}
		root, err := filepath.EvalSymlinks(ws)
		if err != nil {
			continue
		}
		if root == cwd ||
			p.Subfolders && under(root, cwd) ||
			p.Worktrees && linkedWorktree(root, cwd) ||
			p.Subfolders && p.Worktrees && linkedWorktreeBelow(root, cwd) {
			best = max(best, len(root))
		}
	}
	return best, best >= 0
}

// boundExactly matches a workspace or its linked worktree, ignoring Subfolders.
func (p Project) boundExactly(cwd string) bool {
	for _, ws := range p.Workspaces {
		if !filepath.IsAbs(ws) {
			continue
		}
		root, err := filepath.EvalSymlinks(ws)
		if err == nil && (root == cwd || p.Worktrees && linkedWorktree(root, cwd)) {
			return true
		}
	}
	return false
}

func under(root, cwd string) bool {
	if root == cwd {
		return true
	}
	if root == string(filepath.Separator) {
		return strings.HasPrefix(cwd, root)
	}
	return strings.HasPrefix(cwd, root+string(filepath.Separator))
}

// linkedWorktreeBelow accepts cwd anywhere below a linked worktree of root.
// The nearest .git entry decides: a directory is a main checkout, not a worktree.
func linkedWorktreeBelow(root, cwd string) bool {
	dir := cwd
	for {
		info, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			return info.Mode().IsRegular() && linkedWorktree(root, dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// Only trust a worktree registered back in the configured main repository.
// A .git file pointing at someone else's repo is insufficient.
func linkedWorktree(root, cwd string) bool {
	dot := filepath.Join(cwd, ".git")
	info, err := os.Lstat(dot)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 8192 {
		return false
	}
	data, err := os.ReadFile(dot)
	if err != nil {
		return false
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir: ")
	if !ok || !filepath.IsAbs(gitdir) {
		return false
	}
	gitdir = filepath.Clean(gitdir)
	if filepath.Dir(gitdir) != filepath.Join(root, ".git", "worktrees") {
		return false
	}
	back, err := os.ReadFile(filepath.Join(gitdir, "gitdir"))
	return err == nil && strings.TrimSpace(string(back)) == dot
}

func (c Client) Resolve() (Project, error) {
	ps, err := projects(c.Home)
	if err != nil {
		return Project{}, err
	}
	if len(ps) == 0 || !filepath.IsAbs(c.Workspace) {
		return Project{}, ErrUnbound
	}
	cwd, err := filepath.EvalSymlinks(c.Workspace)
	if err != nil {
		return Project{}, err
	}
	var p Project
	depth := -1
	for _, candidate := range ps {
		d, ok := candidate.matchDepth(cwd)
		if ok && d > depth {
			p, depth = candidate, d
		}
	}
	if depth < 0 {
		return Project{}, ErrUnbound
	}
	if c.Reader != Owner && (!ValidReader(c.Reader) || !slices.Contains(p.Readers, c.Reader)) {
		return Project{}, ErrUnbound
	}
	if p.ID != "" {
		if !agenthome.ValidName(p.ID) {
			return Project{}, ErrUnbound
		}
		p.Directory = filepath.Join(c.Home, "shared-memory", p.ID)
	}
	if !filepath.IsAbs(p.Directory) {
		return Project{}, ErrUnbound
	}
	return p, nil
}

// Bind does not change another project's ACL or silently reassign a workspace.
func Bind(home, workspace string, p Project) error {
	if !agenthome.ValidName(p.ID) || len(p.Readers) == 0 {
		return errors.New("provide a lowercase project id and at least one reader")
	}
	for _, r := range p.Readers {
		if !ValidReader(r) {
			return fmt.Errorf("invalid reader %q", r)
		}
	}
	for _, r := range p.Writers {
		if !slices.Contains(p.Readers, r) {
			return fmt.Errorf("writer %q must also be a reader", r)
		}
	}
	ws, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(ws) {
		return ErrUnbound
	}
	if p.Worktrees {
		if st, err := os.Lstat(filepath.Join(ws, ".git")); err != nil || !st.IsDir() {
			return errors.New("run --worktrees in the main Git checkout")
		}
	}
	unlock, err := lock(home)
	if err != nil {
		return err
	}
	defer unlock()
	ps, err := projects(home)
	if err != nil {
		return err
	}
	p.Workspaces = []string{ws}
	p.Directory = ""
	for _, old := range ps {
		if old.ID == p.ID || old.boundExactly(ws) {
			return errors.New("project or workspace already bound, edit shared-memory.json to change access")
		}
		for _, other := range old.Workspaces {
			if p.boundExactly(other) {
				return errors.New("a worktree already has a binding")
			}
		}
	}
	dir := filepath.Join(home, "shared-memory", p.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(append(ps, p), "", "  ")
	if err != nil {
		return err
	}
	return webfiles.AtomicWriteMode(filepath.Join(home, "shared-memory.json"), append(data, '\n'), 0600)
}

// Recall is opt-in. Stable preferences are owner-curated and shared only
// with the readers of a bound workspace.
func Recall(home, workspace, reader, query string) (string, error) {
	return (Client{home, workspace, reader}).Recall(query, "")
}

// Preferences gives the short text that the owner wrote for every agent.
func (c Client) Preferences() string {
	data, err := readRegular(filepath.Join(c.Home, "shared-memory", "preferences.md"), 4096)
	if err != nil || secretlike.Match(string(data)) {
		return ""
	}
	pref := []rune(strings.Join(strings.Fields(string(data)), " "))
	if len(pref) == 0 {
		return ""
	}
	return "Owner preferences: " + string(pref[:min(400, len(pref))])
}

func (c Client) Recall(query, session string) (string, error) {
	if strings.TrimSpace(query) == "" {
		return "", nil
	}
	p, err := c.Resolve()
	if errors.Is(err, ErrUnbound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	notes, err := Load(p.Directory)
	if err != nil {
		return "", err
	}
	text := Render(Rank(query, notes))
	if p.ID != "" {
		text = strings.TrimSpace(c.Preferences() + "\n" + text)
	}
	if session != "" && text != "" && c.repeated(session, text) {
		return "", nil
	}
	return text, nil
}

// Hooks start a fresh process for each invocation. Cache only a digest of
// the last block, scoped to this session. At most 256 slots are used.
// Collisions or an unwritable cache only cause an extra reminder.
func (c Client) repeated(session, text string) bool {
	key := c.Reader + "\x00" + c.Workspace + "\x00" + session
	slot := sha256.Sum256([]byte(key))
	want := sha256.Sum256([]byte(key + "\x00" + text))
	path := filepath.Join(c.Home, "shared-memory", fmt.Sprintf(".recent-%02x", slot[0]))
	if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.Size() == 32 && time.Since(info.ModTime()) < 30*time.Minute {
		if data, err := os.ReadFile(path); err == nil && string(data) == string(want[:]) {
			return true
		}
	}
	// A lost cache entry is harmless. Only durable notes need an fsync.
	if f, err := os.CreateTemp(filepath.Dir(path), ".recent-tmp-*"); err == nil {
		_, writeErr := f.Write(want[:])
		if closeErr := f.Close(); writeErr != nil || closeErr != nil || os.Rename(f.Name(), path) != nil {
			_ = os.Remove(f.Name())
		}
	}
	return false
}
