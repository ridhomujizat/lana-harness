package usage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ompLine is the subset of one OMP JSONL line the reader needs.
type ompLine struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Timestamp json.RawMessage `json:"timestamp"`
	Cwd       string          `json:"cwd"`
	Message   struct {
		Role     string `json:"role"`
		Model    string `json:"model"`
		Provider string `json:"provider"`
		Usage    *struct {
			Input       int64 `json:"input"`
			CacheRead   int64 `json:"cacheRead"`
			CacheWrite  int64 `json:"cacheWrite"`
			Output      int64 `json:"output"`
			TotalTokens int64 `json:"totalTokens"`
			Cost        *struct {
				Total float64 `json:"total"`
			} `json:"cost"`
		} `json:"usage"`
	} `json:"message"`
}

// readOMP reads complete newline-terminated lines from start. session and
// project are the values a previous scan stored; an incremental read does not
// see the session line again.
func readOMP(path string, start int64, session, project string) (readResult, error) {
	res := readResult{offset: start, session: session, project: project}
	file, err := os.Open(path)
	if err != nil {
		return readResult{}, fmt.Errorf("usage: open omp file %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	if start > 0 {
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return readResult{}, fmt.Errorf("usage: seek omp file %s: %w", path, err)
		}
	}

	fallbackSession := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			res.offset += int64(len(line))
			if bytes.Contains(line, []byte(`"usage"`)) || bytes.Contains(line, []byte(`"session"`)) {
				decodeOMPLine(line, fallbackSession, &res)
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return res, fmt.Errorf("usage: read omp file %s: %w", path, readErr)
		}
		if len(line) > 0 && line[len(line)-1] != '\n' {
			break
		}
	}

	if res.session == "" {
		res.session = fallbackSession
	}
	return res, nil
}

// decodeOMPLine records the session header or counts one assistant message.
func decodeOMPLine(line []byte, fallbackSession string, res *readResult) {
	var entry ompLine
	if err := json.Unmarshal(line, &entry); err != nil {
		return
	}
	if entry.Type == "session" {
		if entry.ID != "" {
			res.session = entry.ID
		}
		if entry.Cwd != "" {
			res.project = filepath.Base(entry.Cwd)
		}
		return
	}
	if entry.Type != "message" || entry.Message.Role != "assistant" || entry.Message.Usage == nil {
		return
	}
	usage := entry.Message.Usage
	if usage.TotalTokens <= 0 {
		return
	}
	at, ok := parseOMPTimestamp(entry.Timestamp)
	if !ok {
		return
	}

	model := entry.Message.Model
	if entry.Message.Provider != "" {
		model = entry.Message.Provider + "/" + model
	}
	var cost float64
	if usage.Cost != nil {
		cost = usage.Cost.Total
	}

	session := res.session
	if session == "" {
		session = fallbackSession
	}
	res.rows = append(res.rows, Row{
		Hour:         at.UTC().Truncate(time.Hour).UnixMilli(),
		Source:       SourceOMP,
		Session:      session,
		Project:      res.project,
		Model:        model,
		Calls:        1,
		Input:        usage.Input,
		CacheRead:    usage.CacheRead,
		CacheWrite5m: usage.CacheWrite,
		Output:       usage.Output,
		CostUSD:      cost,
	})
}

// parseOMPTimestamp accepts the RFC3339 string OMP writes today and a unix
// millisecond number if a file stores one.
func parseOMPTimestamp(raw json.RawMessage) (time.Time, bool) {
	if len(raw) == 0 {
		return time.Time{}, false
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return time.Time{}, false
		}
		at, err := time.Parse(time.RFC3339, text)
		if err != nil {
			return time.Time{}, false
		}
		return at, true
	}
	var millis int64
	if err := json.Unmarshal(raw, &millis); err == nil {
		return time.UnixMilli(millis), true
	}
	var value float64
	if err := json.Unmarshal(raw, &value); err == nil {
		return time.UnixMilli(int64(value)), true
	}
	return time.Time{}, false
}
