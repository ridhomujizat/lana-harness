// Package dshchat reads Lana's journal of a dsh ACP session into the chat
// items the Workbench chat view shows (spec 101, API-WBA-010), and parses the
// simple terminal that `lana workbench dsh` draws. dsh rewrites its own
// compressed session file as a whole, so the chat view reads Lana's journal
// instead of dsh's file.
package dshchat

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Agent is the session's Agent value for dsh.
const Agent = "dsh"

// Journal record types, one per JSON line. Messages (user, assistant,
// thinking), tool steps (tool_call, tool_result), asks and answers are the
// records API-WBA-010 requires; session, usage and turn_end carry the
// conversation identity, context use and turn outcome the chat view needs.
const (
	RecordSession    = "session"
	RecordUser       = "user"
	RecordAssistant  = "assistant"
	RecordThinking   = "thinking"
	RecordToolCall   = "tool_call"
	RecordToolResult = "tool_result"
	RecordAsk        = "ask"
	RecordAnswer     = "answer"
	RecordUsage      = "usage"
	RecordTurnEnd    = "turn_end"
)

// Record is one journal line. Fields are used by the record types that need
// them; the rest are omitted.
type Record struct {
	Type string `json:"type"`
	At   string `json:"at,omitempty"`

	// Session header (RecordSession).
	SessionID string `json:"session_id,omitempty"`
	Cwd       string `json:"cwd,omitempty"`
	Model     string `json:"model,omitempty"`
	Resume    bool   `json:"resume,omitempty"`

	// Messages and tool steps.
	ID     string          `json:"id,omitempty"`
	Text   string          `json:"text,omitempty"`
	Name   string          `json:"name,omitempty"`
	Input  json.RawMessage `json:"input,omitempty"`
	Status string          `json:"status,omitempty"`

	// Asks and answers (RecordAsk, RecordAnswer).
	AskID   string      `json:"ask_id,omitempty"`
	Kind    string      `json:"kind,omitempty"`
	Title   string      `json:"title,omitempty"`
	Body    string      `json:"body,omitempty"`
	Options []AskOption `json:"options,omitempty"`
	Option  string      `json:"option,omitempty"`
	Key     string      `json:"key,omitempty"`
	Label   string      `json:"label,omitempty"`

	// Usage (RecordUsage) and turn outcome (RecordTurnEnd).
	Used       int64  `json:"used,omitempty"`
	Size       int64  `json:"size,omitempty"`
	StopReason string `json:"stop_reason,omitempty"`
	Error      string `json:"error,omitempty"`
}

// AskOption is one choice of an ask. Key is the short key the simple terminal
// accepts ("1", "2"); OptionID is the ACP option id answered to dsh ("allow-once").
type AskOption struct {
	Key      string `json:"key"`
	OptionID string `json:"option_id,omitempty"`
	Label    string `json:"label"`
	Kind     string `json:"kind,omitempty"`
}

// Journal appends JSON lines to a journal file with mode 0600. It is safe for
// concurrent use.
type Journal struct {
	mu sync.Mutex
	f  *os.File
}

// OpenJournal opens path for appending, creating its parent folder and the
// file with mode 0600. An existing file is narrowed to 0600.
func OpenJournal(path string) (*Journal, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("dshchat: empty journal path")
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("dshchat: create journal folder: %w", err)
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("dshchat: open journal %s: %w", path, err)
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("dshchat: set journal mode %s: %w", path, err)
	}
	return &Journal{f: f}, nil
}

// Write appends one record as a JSON line. The line is written whole before
// Write returns, so a reader polling the file sees it at once.
func (j *Journal) Write(rec Record) error {
	if j == nil || j.f == nil {
		return errors.New("dshchat: journal is closed")
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("dshchat: encode journal record: %w", err)
	}
	line = append(line, '\n')
	j.mu.Lock()
	defer j.mu.Unlock()
	if _, err := j.f.Write(line); err != nil {
		return fmt.Errorf("dshchat: write journal: %w", err)
	}
	return nil
}

// Close closes the journal file.
func (j *Journal) Close() error {
	if j == nil || j.f == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	f := j.f
	j.f = nil
	return f.Close()
}

// SessionInfo is the conversation identity and settings a journal's session
// header records.
type SessionInfo struct {
	ID      string
	Cwd     string
	Model   string
	At      time.Time
	Resume  bool
	Started bool
}

// sessionHeaderMax bounds the bytes ReadSession reads looking for the first
// session header.
const sessionHeaderMax = 256 << 10

// ReadSession reads the first session header of the journal at path without
// reading the whole journal. A missing or empty journal reports false.
func ReadSession(path string) (SessionInfo, bool) {
	f, err := os.Open(path)
	if err != nil {
		return SessionInfo{}, false
	}
	defer func() { _ = f.Close() }()

	r := bufio.NewReaderSize(io.LimitReader(f, sessionHeaderMax), 64*1024)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			var rec Record
			if json.Unmarshal(bytesTrimSpaceJSON(line), &rec) == nil && rec.Type == RecordSession {
				return sessionInfoOf(rec), true
			}
		}
		if err != nil {
			return SessionInfo{}, false
		}
	}
}

// sessionInfoOf converts a session record to SessionInfo.
func sessionInfoOf(rec Record) SessionInfo {
	info := SessionInfo{
		ID:      rec.SessionID,
		Cwd:     rec.Cwd,
		Model:   rec.Model,
		Resume:  rec.Resume,
		Started: true,
	}
	if rec.At != "" {
		if at, err := time.Parse(time.RFC3339Nano, rec.At); err == nil {
			info.At = at
		}
	}
	return info
}

// bytesTrimSpaceJSON trims whitespace around a JSON line.
func bytesTrimSpaceJSON(line []byte) []byte {
	start, end := 0, len(line)
	for start < end {
		switch line[start] {
		case ' ', '\t', '\r', '\n':
			start++
		default:
			goto leftDone
		}
	}
leftDone:
	for end > start {
		switch line[end-1] {
		case ' ', '\t', '\r', '\n':
			end--
		default:
			goto rightDone
		}
	}
rightDone:
	return line[start:end]
}

// dshIDPattern is the canonical UUID shape ACP gives a session: dsh creates
// session ids with randomUUID().
var dshIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ValidID reports whether id can be an ACP session id of dsh.
func ValidID(id string) bool { return dshIDPattern.MatchString(id) }
