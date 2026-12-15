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

// codexLine is the subset of one Codex rollout JSONL line the reader needs
// (REQ-WCX-006). Every line carries a top-level timestamp and a typed payload.
type codexLine struct {
	Type      string       `json:"type"`
	Timestamp string       `json:"timestamp"`
	Payload   codexPayload `json:"payload"`
}

// codexPayload is the payload of a session_meta, turn_context or event_msg
// line. Only the fields the usage reader needs are decoded.
type codexPayload struct {
	Type           string `json:"type"`
	ID             string `json:"id"`
	Cwd            string `json:"cwd"`
	Model          string `json:"model"`
	ThreadSettings struct {
		Model string `json:"model"`
	} `json:"thread_settings"`
	Info *struct {
		// LastTokenUsage is the usage of one model call. total_token_usage
		// accumulates the whole thread, so counting it would double count.
		LastTokenUsage *struct {
			InputTokens           int64 `json:"input_tokens"`
			CachedInputTokens     int64 `json:"cached_input_tokens"`
			OutputTokens          int64 `json:"output_tokens"`
			ReasoningOutputTokens int64 `json:"reasoning_output_tokens"`
		} `json:"last_token_usage"`
	} `json:"info"`
}

// readCodex reads complete newline-terminated lines from start and returns the
// rows of the token_count events they hold (REQ-WCX-006). session, project and
// model are the values a previous scan stored; an incremental read does not see
// the header lines again.
func readCodex(path string, start int64, session, project, model string) (readResult, error) {
	res := readResult{offset: start, session: session, project: project, model: model}
	file, err := os.Open(path)
	if err != nil {
		return readResult{}, fmt.Errorf("usage: open codex file %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()
	if start > 0 {
		if _, err := file.Seek(start, io.SeekStart); err != nil {
			return readResult{}, fmt.Errorf("usage: seek codex file %s: %w", path, err)
		}
	}

	fallbackSession := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	reader := bufio.NewReader(file)
	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			res.offset += int64(len(line))
			if bytes.Contains(line, []byte(`"session_meta"`)) ||
				bytes.Contains(line, []byte(`"turn_context"`)) ||
				bytes.Contains(line, []byte(`"thread_settings_applied"`)) ||
				bytes.Contains(line, []byte(`"token_count"`)) {
				decodeCodexLine(line, fallbackSession, &res)
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return res, fmt.Errorf("usage: read codex file %s: %w", path, readErr)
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

// decodeCodexLine records the session id, project and model, or counts one
// token_count event (REQ-WCX-006).
func decodeCodexLine(line []byte, fallbackSession string, res *readResult) {
	var entry codexLine
	if err := json.Unmarshal(line, &entry); err != nil {
		return
	}
	switch entry.Type {
	case "session_meta":
		if entry.Payload.ID != "" {
			res.session = entry.Payload.ID
		}
		if entry.Payload.Cwd != "" {
			res.project = filepath.Base(entry.Payload.Cwd)
		}
		return
	case "turn_context":
		if entry.Payload.Model != "" {
			res.model = entry.Payload.Model
		}
		return
	case "event_msg":
	default:
		return
	}

	switch entry.Payload.Type {
	case "thread_settings_applied":
		if entry.Payload.ThreadSettings.Model != "" {
			res.model = entry.Payload.ThreadSettings.Model
		}
		return
	case "token_count":
	default:
		return
	}

	info := entry.Payload.Info
	if info == nil || info.LastTokenUsage == nil {
		return
	}
	at, err := time.Parse(time.RFC3339, entry.Timestamp)
	if err != nil {
		return
	}

	last := info.LastTokenUsage
	// Codex's input_tokens includes the cached input, like Command Code's
	// inputTokens (REQ-USG-012).
	input := max(last.InputTokens-last.CachedInputTokens, 0)
	cacheRead := last.CachedInputTokens
	// reasoning_output_tokens is part of output_tokens, so it is not counted
	// apart.
	output := last.OutputTokens

	session := res.session
	if session == "" {
		session = fallbackSession
	}
	row := Row{
		Hour:      at.UTC().Truncate(time.Hour).UnixMilli(),
		Source:    SourceCodex,
		Session:   session,
		Project:   res.project,
		Model:     res.model,
		Calls:     1,
		Input:     input,
		CacheRead: cacheRead,
		Output:    output,
	}
	if price, ok := PriceFor(res.model, false); ok {
		row.CostUSD = costUSD(price, input, cacheRead, 0, 0, output, 0)
	} else {
		row.Unpriced = row.Tokens()
	}
	res.rows = append(res.rows, row)
}
