package agychat

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// idPattern is a canonical UUID: 8-4-4-4-12 hex digits, case-insensitive.
var idPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ValidID reports whether id may name an agy conversation.
func ValidID(id string) bool {
	return idPattern.MatchString(id)
}

const (
	transcriptFile     = "transcript.jsonl"
	fullTranscriptFile = "transcript_full.jsonl"
)

// TranscriptPath returns the transcript path of a conversation under home. It
// prefers transcript_full.jsonl when that file exists, because the full
// transcript is uncut while transcript.jsonl truncates long fields; otherwise
// it returns the plain transcript.jsonl path.
func TranscriptPath(home, conversationID string) string {
	if home == "" || conversationID == "" {
		return ""
	}
	dir := filepath.Join(home, ".gemini", "antigravity-cli", "brain", conversationID,
		".system_generated", "logs")
	full := filepath.Join(dir, fullTranscriptFile)
	if info, err := os.Stat(full); err == nil && info.Mode().IsRegular() {
		return full
	}
	return filepath.Join(dir, transcriptFile)
}

// historyTail is how much of the end of history.jsonl LocateFromHistory reads.
const historyTail = 256 << 10

// historyEntry is one line of agy's history.jsonl.
type historyEntry struct {
	Display        string `json:"display"`
	Timestamp      int64  `json:"timestamp"`
	Workspace      string `json:"workspace"`
	ConversationID string `json:"conversationId"`
}

// LocateFromHistory finds the newest agy conversation whose history entry names
// cwd as its workspace and is not older than since. It reads at most the last
// 256 KB of history.jsonl. It reports false when there is no such entry.
func LocateFromHistory(home, cwd string, since time.Time) (string, bool) {
	if home == "" || cwd == "" {
		return "", false
	}
	f, err := os.Open(filepath.Join(home, ".gemini", "antigravity-cli", "history.jsonl"))
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return "", false
	}
	var off int64
	if info.Size() > historyTail {
		off = info.Size() - historyTail
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(f, historyTail))
	if err != nil {
		return "", false
	}

	lines := bytes.Split(data, []byte("\n"))
	if off > 0 && len(lines) > 0 {
		lines = lines[1:] // the first line is a partial one
	}
	complete := bytes.HasSuffix(data, []byte("\n"))

	bestID := ""
	var bestAt time.Time
	found := false
	for i, raw := range lines {
		if i == len(lines)-1 && !complete {
			break // an unterminated last line may still be written
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			continue
		}
		var e historyEntry
		if json.Unmarshal(raw, &e) != nil {
			continue
		}
		if !ValidID(e.ConversationID) || !samePath(e.Workspace, cwd) {
			continue
		}
		at := time.UnixMilli(e.Timestamp)
		if at.Before(since) {
			continue
		}
		if !found || !at.Before(bestAt) {
			bestID, bestAt, found = e.ConversationID, at, true
		}
	}
	if !found {
		return "", false
	}
	return TranscriptPath(home, bestID), true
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
