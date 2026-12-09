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

// cmdLine is the subset of one Command Code JSONL line the reader needs. The
// session header and the message lines both carry id and cwd-like fields, so
// the type tells them apart.
type cmdLine struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Timestamp json.RawMessage `json:"timestamp"`
	Cwd       string          `json:"cwd"`
	Model     string          `json:"model"`
	Usage     *struct {
		InputTokens      int64   `json:"inputTokens"`
		OutputTokens     int64   `json:"outputTokens"`
		CacheReadTokens  int64   `json:"cacheReadTokens"`
		CacheWriteTokens int64   `json:"cacheWriteTokens"`
		CostUSD          float64 `json:"costUsd"`
	} `json:"usage"`
}

// readCmd reads complete newline-terminated lines from start. session and
// project are the values a previous scan stored; an incremental read does not
// see the session line again. recent holds the message ids already counted,
// so a duplicate line counts once.
func readCmd(path string, start int64, recent []string, session, project string) (readResult, error) {
	res := readResult{
		offset:    start,
		recentIDs: append([]string(nil), recent...),
		session:   session,
		project:   project,
	}
	file, err := os.Open(path)
	if err != nil {
		return readResult{}, fmt.Errorf("usage: open cmd file %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	if start > 0 {
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return readResult{}, fmt.Errorf("usage: seek cmd file %s: %w", path, err)
		}
	}

	seen := make(map[string]struct{}, len(recent))
	for _, id := range recent {
		seen[id] = struct{}{}
	}
	fallbackSession := strings.TrimSuffix(filepath.Base(path), ".jsonl")

	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			res.offset += int64(len(line))
			if bytes.Contains(line, []byte(`"usage"`)) || bytes.Contains(line, []byte(`"session"`)) {
				decodeCmdLine(line, fallbackSession, seen, &res)
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return res, fmt.Errorf("usage: read cmd file %s: %w", path, readErr)
		}
		if len(line) > 0 && line[len(line)-1] != '\n' {
			break
		}
	}

	if res.session == "" {
		res.session = fallbackSession
	}
	if len(res.recentIDs) > recentLimit {
		res.recentIDs = res.recentIDs[len(res.recentIDs)-recentLimit:]
	}
	return res, nil
}

// decodeCmdLine records the session header or counts one message call.
func decodeCmdLine(line []byte, fallbackSession string, seen map[string]struct{}, res *readResult) {
	var entry cmdLine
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
	if entry.Type != "message" || entry.Usage == nil {
		return
	}
	if entry.ID != "" {
		if _, duplicate := seen[entry.ID]; duplicate {
			return
		}
		seen[entry.ID] = struct{}{}
		res.recentIDs = append(res.recentIDs, entry.ID)
	}
	at, ok := parseOMPTimestamp(entry.Timestamp)
	if !ok {
		return
	}

	// Command Code inputTokens already includes the cache-read tokens.
	input := max(entry.Usage.InputTokens-entry.Usage.CacheReadTokens, 0)
	cacheRead := entry.Usage.CacheReadTokens
	cacheWrite := entry.Usage.CacheWriteTokens
	output := entry.Usage.OutputTokens

	session := res.session
	if session == "" {
		session = fallbackSession
	}
	row := Row{
		Hour:         at.UTC().Truncate(time.Hour).UnixMilli(),
		Source:       SourceCmd,
		Session:      session,
		Project:      res.project,
		Model:        entry.Model,
		Calls:        1,
		Input:        input,
		CacheRead:    cacheRead,
		CacheWrite5m: cacheWrite,
		Output:       output,
	}
	switch {
	case entry.Usage.CostUSD > 0:
		row.CostUSD = entry.Usage.CostUSD
		row.CostGiven = true
	case row.Tokens() > 0:
		if price, ok := PriceFor(entry.Model, false); ok {
			row.CostUSD = costUSD(price, input, cacheRead, cacheWrite, 0, output, 0)
		} else {
			row.Unpriced = row.Tokens()
		}
	}
	res.rows = append(res.rows, row)
}
