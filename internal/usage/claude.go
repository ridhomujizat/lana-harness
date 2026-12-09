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

// recentLimit is how many message keys a Claude Code file remembers between
// scans so a call split across two scans counts once.
const recentLimit = 200

// claudeLine is the subset of one Claude Code JSONL line the reader needs.
type claudeLine struct {
	Type      string `json:"type"`
	Timestamp string `json:"timestamp"`
	SessionID string `json:"sessionId"`
	RequestID string `json:"requestId"`
	Cwd       string `json:"cwd"`
	Message   struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage *struct {
			InputTokens              int64 `json:"input_tokens"`
			CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
			CacheCreation            *struct {
				Ephemeral5mInputTokens int64 `json:"ephemeral_5m_input_tokens"`
				Ephemeral1hInputTokens int64 `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
			OutputTokens int64  `json:"output_tokens"`
			Speed        string `json:"speed"`
		} `json:"usage"`
	} `json:"message"`
}

// readClaude reads complete newline-terminated lines from start and returns
// the usage rows they hold. A trailing line without a newline is neither
// counted nor consumed, so the next scan sees it again.
func readClaude(path string, start int64, recent []string) (readResult, error) {
	res := readResult{offset: start, recentIDs: append([]string(nil), recent...)}
	file, err := os.Open(path)
	if err != nil {
		return readResult{}, fmt.Errorf("usage: open claude file %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	if start > 0 {
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return readResult{}, fmt.Errorf("usage: seek claude file %s: %w", path, err)
		}
	}

	seen := make(map[string]struct{}, len(recent))
	for _, key := range recent {
		seen[key] = struct{}{}
	}
	fallbackSession := strings.TrimSuffix(filepath.Base(path), ".jsonl")

	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			res.offset += int64(len(line))
			if bytes.Contains(line, []byte(`"usage"`)) {
				decodeClaudeLine(line, fallbackSession, seen, &res)
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return res, fmt.Errorf("usage: read claude file %s: %w", path, readErr)
		}
		if len(line) > 0 && line[len(line)-1] != '\n' {
			break
		}
	}

	if len(res.recentIDs) > recentLimit {
		res.recentIDs = res.recentIDs[len(res.recentIDs)-recentLimit:]
	}
	return res, nil
}

// decodeClaudeLine counts one complete JSONL line when it is an assistant
// call with usage that is not synthetic.
func decodeClaudeLine(line []byte, fallbackSession string, seen map[string]struct{}, res *readResult) {
	var entry claudeLine
	if err := json.Unmarshal(line, &entry); err != nil {
		return
	}
	if entry.Type != "assistant" || entry.Message.Usage == nil || entry.Message.Model == "<synthetic>" {
		return
	}
	ts, err := time.Parse(time.RFC3339, entry.Timestamp)
	if err != nil {
		return
	}

	if entry.Message.ID != "" {
		key := entry.Message.ID + "\x00" + entry.RequestID
		if _, duplicate := seen[key]; duplicate {
			return
		}
		seen[key] = struct{}{}
		res.recentIDs = append(res.recentIDs, key)
	}

	usage := entry.Message.Usage
	input := usage.InputTokens
	cacheRead := usage.CacheReadInputTokens
	var cacheWrite5m, cacheWrite1h int64
	if usage.CacheCreation != nil {
		cacheWrite5m = usage.CacheCreation.Ephemeral5mInputTokens
		cacheWrite1h = usage.CacheCreation.Ephemeral1hInputTokens
	} else {
		cacheWrite5m = usage.CacheCreationInputTokens
	}
	output := usage.OutputTokens
	fast := usage.Speed == "fast"

	session := entry.SessionID
	if session == "" {
		session = fallbackSession
	}
	project := ""
	if entry.Cwd != "" {
		project = filepath.Base(entry.Cwd)
	}

	row := Row{
		Hour:         ts.UTC().Truncate(time.Hour).UnixMilli(),
		Source:       SourceClaude,
		Session:      session,
		Project:      project,
		Model:        entry.Message.Model,
		Fast:         fast,
		Calls:        1,
		Input:        input,
		CacheRead:    cacheRead,
		CacheWrite5m: cacheWrite5m,
		CacheWrite1h: cacheWrite1h,
		Output:       output,
	}
	if price, ok := PriceFor(entry.Message.Model, fast); ok {
		row.CostUSD = costUSD(price, input, cacheRead, cacheWrite5m, cacheWrite1h, output, 0)
	} else {
		row.Unpriced = row.Tokens()
	}
	res.rows = append(res.rows, row)
}
