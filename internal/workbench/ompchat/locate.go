// Package ompchat turns an OMP session transcript into the chat items the
// Workbench chat view shows, and reads the live state and open dialogs from an
// OMP pane's screen rows. OMP is @oh-my-pi/pi-coding-agent; its transcript is
// a JSONL file under the agent directory's sessions folder and its TUI asks for
// permissions and questions with dialog boxes drawn on the screen.
package ompchat

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// idPattern is the lowercase UUID OMP accepts for --session-id and writes in
// its session header.
var idPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidID reports whether id may name an OMP conversation.
func ValidID(id string) bool {
	return idPattern.MatchString(id)
}

// Header is the identity OMP writes in the first "session" line of a session
// file. Started is the session's timestamp.
type Header struct {
	ID      string
	Cwd     string
	Started time.Time
}

// Location is a located OMP conversation: its transcript path and agent
// directory. Path is empty while a known id has no file yet.
type Location struct {
	Path     string
	ID       string
	Cwd      string
	Started  time.Time
	AgentDir string
}

// SessionDir is one agent directory and its sessions folder.
type SessionDir struct {
	AgentDir string
	Sessions string
}

// SessionDirs returns the agent and sessions directories to search. A named
// profile's config dir is used alone, so another account's sessions are never
// read; an empty config dir is the owner's ~/.omp/agent.
func SessionDirs(configDir, home string) []SessionDir {
	clean := filepath.Clean
	var dirs []SessionDir
	add := func(agentDir string) {
		dirs = append(dirs, SessionDir{
			AgentDir: agentDir,
			Sessions: filepath.Join(agentDir, "sessions"),
		})
	}
	if configDir != "" {
		agent := clean(configDir)
		if isDir(agent) && isDir(filepath.Join(agent, "sessions")) {
			add(agent)
			return dirs
		}
		if isDir(filepath.Join(agent, "agent", "sessions")) {
			add(filepath.Join(agent, "agent"))
			return dirs
		}
		add(agent)
		return dirs
	}
	agentDir := ""
	if home != "" {
		agentDir = filepath.Join(clean(home), ".omp", "agent")
	}
	if envDir := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR")); envDir != "" {
		agentDir = clean(envDir)
	}
	if agentDir != "" {
		sessions := filepath.Join(agentDir, "sessions")
		if envSessions := strings.TrimSpace(os.Getenv("PI_CODING_AGENT_SESSION_DIR")); envSessions != "" {
			sessions = clean(envSessions)
		}
		dirs = append(dirs, SessionDir{AgentDir: agentDir, Sessions: sessions})
	}
	return dirs
}

// isDir reports whether path is a directory.
func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// ProfileAgentDirs returns the existing agent directories of OMP's named
// profiles under <home>/.omp/profiles/<name>/agent.
func ProfileAgentDirs(home string) []string {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	root := filepath.Join(filepath.Clean(home), ".omp", "profiles")
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var dirs []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		agent := filepath.Join(root, e.Name(), "agent")
		if isDir(agent) {
			dirs = append(dirs, agent)
		}
	}
	sort.Strings(dirs)
	return dirs
}

// ReadHeader reads the "session" header line from a session file, looking at
// no more than the first 5 lines and the first 64 KiB. A missing or garbled
// header is not an error.
func ReadHeader(path string) (Header, bool) {
	f, err := os.Open(path)
	if err != nil {
		return Header{}, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, 64<<10))
	if err != nil {
		return Header{}, false
	}
	lines := strings.Split(string(data), "\n")
	for i := 0; i < len(lines) && i < 5; i++ {
		var rec struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			Cwd       string `json:"cwd"`
			Timestamp string `json:"timestamp"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(lines[i])), &rec) != nil {
			continue
		}
		if rec.Type == "session" && rec.ID != "" {
			h := Header{ID: rec.ID, Cwd: rec.Cwd}
			if at, perr := time.Parse(time.RFC3339Nano, rec.Timestamp); perr == nil {
				h.Started = at
			}
			return h, true
		}
	}
	return Header{}, false
}

// LocateByID finds the session file of id under the configured account. It
// reports false when the id is not valid or no file with a matching header
// exists.
func LocateByID(configDir, home, id string) (Location, bool) {
	if !ValidID(id) {
		return Location{}, false
	}
	for _, dir := range SessionDirs(configDir, home) {
		var matches []string
		for _, pattern := range []string{
			filepath.Join(dir.Sessions, "*", "*_"+id+".jsonl"),
			filepath.Join(dir.Sessions, "*_"+id+".jsonl"),
		} {
			found, _ := filepath.Glob(pattern)
			matches = append(matches, found...)
		}
		sort.Slice(matches, func(i, j int) bool {
			ai, aj := fileModTime(matches[i]), fileModTime(matches[j])
			if !ai.Equal(aj) {
				return ai.Before(aj)
			}
			return matches[i] < matches[j]
		})
		for i := len(matches) - 1; i >= 0; i-- {
			h, ok := ReadHeader(matches[i])
			if !ok || h.ID != id {
				continue
			}
			started := h.Started
			if started.IsZero() {
				started = fileModTime(matches[i])
			}
			return Location{
				Path:     matches[i],
				ID:       id,
				Cwd:      h.Cwd,
				Started:  started,
				AgentDir: dir.AgentDir,
			}, true
		}
	}
	return Location{}, false
}

// LocateInFolder finds the newest OMP session whose header cwd is cwd and
// which started no earlier than since. A zero since accepts any start time.
func LocateInFolder(configDir, home, cwd string, since time.Time) (Location, bool) {
	if cwd == "" {
		return Location{}, false
	}
	cutoff := since.Add(-5 * time.Second)
	var best Location
	found := false
	for _, dir := range SessionDirs(configDir, home) {
		for _, path := range sessionFiles(dir.Sessions) {
			if !since.IsZero() && fileModTime(path).Before(cutoff) {
				continue
			}
			h, ok := ReadHeader(path)
			if !ok || !samePath(h.Cwd, cwd) {
				continue
			}
			started := h.Started
			if started.IsZero() {
				started = fileModTime(path)
			}
			if !since.IsZero() && started.Before(cutoff) {
				continue
			}
			if !found || started.After(best.Started) ||
				(started.Equal(best.Started) && fileModTime(path).After(fileModTime(best.Path))) {
				best = Location{
					Path:     path,
					ID:       h.ID,
					Cwd:      h.Cwd,
					Started:  started,
					AgentDir: dir.AgentDir,
				}
				found = true
			}
		}
	}
	return best, found
}

// sessionFiles lists the *.jsonl files directly below root and one level of
// subdirectories (OMP's <sessions>/<encoded-cwd>/<ts>_<id>.jsonl layout).
func sessionFiles(root string) []string {
	var files []string
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	for _, e := range entries {
		if e.IsDir() {
			sub, serr := os.ReadDir(filepath.Join(root, e.Name()))
			if serr != nil {
				continue
			}
			for _, f := range sub {
				if !f.IsDir() && strings.HasSuffix(f.Name(), ".jsonl") {
					files = append(files, filepath.Join(root, e.Name(), f.Name()))
				}
			}
			continue
		}
		if strings.HasSuffix(e.Name(), ".jsonl") {
			files = append(files, filepath.Join(root, e.Name()))
		}
	}
	return files
}

// fileModTime returns a file's modification time, or the zero time.
func fileModTime(path string) time.Time {
	st, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

// samePath reports whether two paths name the same directory, comparing cleaned
// paths and then their symlink-resolved forms.
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ca == cb {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(ca); err == nil {
		ca = resolved
	}
	if resolved, err := filepath.EvalSymlinks(cb); err == nil {
		cb = resolved
	}
	return ca == cb
}
