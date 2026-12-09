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

	"github.com/klauspost/compress/zstd"
)

// Defensive limits for one DeepSeek Harness session file. A file above either
// limit is treated as corrupt and keeps its previous rows.
const (
	maxDshBytes     = 512 << 20
	maxDshLineBytes = 64 << 20
)

// dshLine is the subset of one DeepSeek Harness JSONL line the reader needs.
type dshLine struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CreatedAt int64  `json:"createdAt"`
	Cwd       string `json:"cwd"`
	Time      int64  `json:"time"`
	Data      struct {
		Usage *struct {
			InputTokens      int64 `json:"inputTokens"`
			OutputTokens     int64 `json:"outputTokens"`
			CacheReadTokens  int64 `json:"cacheReadTokens"`
			CacheWriteTokens int64 `json:"cacheWriteTokens"`
			TotalTokens      int64 `json:"totalTokens"`
		} `json:"usage"`
		Message struct {
			Source struct {
				Model string `json:"model"`
			} `json:"source"`
		} `json:"message"`
	} `json:"data"`
}

// readDsh decompresses and reads a whole DeepSeek Harness session file. The
// file is rewritten as a whole, so the caller re-reads it fully and replaces
// the rows it stored before.
func readDsh(path string) ([]Row, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("usage: open dsh file %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()

	decoder, err := zstd.NewReader(file)
	if err != nil {
		return nil, fmt.Errorf("usage: open dsh stream %s: %w", path, err)
	}
	defer decoder.Close()

	limited := io.LimitReader(decoder, maxDshBytes+1)
	reader := bufio.NewReader(limited)
	var total int64
	var session, project string
	rows := []Row{}
	for {
		line, readErr := reader.ReadBytes('\n')
		total += int64(len(line))
		if total > maxDshBytes {
			return nil, fmt.Errorf("usage: dsh file %s exceeds %d bytes", path, maxDshBytes)
		}
		if int64(len(line)) > maxDshLineBytes {
			return nil, fmt.Errorf("usage: dsh line in %s exceeds %d bytes", path, maxDshLineBytes)
		}
		if len(line) > 0 {
			decodeDshLine(bytes.TrimSuffix(line, []byte("\n")), &session, &project, &rows)
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return nil, fmt.Errorf("usage: read dsh file %s: %w", path, readErr)
		}
	}
	return rows, nil
}

// decodeDshLine records the session header or counts one assistant message.
func decodeDshLine(line []byte, session, project *string, rows *[]Row) {
	var entry dshLine
	if err := json.Unmarshal(line, &entry); err != nil {
		return
	}
	if entry.Type == "session" {
		*session = strings.TrimPrefix(entry.ID, "session-")
		if entry.Cwd != "" {
			*project = filepath.Base(entry.Cwd)
		}
		return
	}
	if entry.Type != "assistant/message" || entry.Data.Usage == nil {
		return
	}
	usage := entry.Data.Usage
	// DeepSeek Harness inputTokens excludes cache reads.
	input := usage.InputTokens
	cacheRead := usage.CacheReadTokens
	cacheWrite := usage.CacheWriteTokens
	output := usage.OutputTokens
	if input+cacheRead+cacheWrite+output <= 0 || entry.Time <= 0 {
		return
	}
	row := Row{
		Hour:         time.UnixMilli(entry.Time).UTC().Truncate(time.Hour).UnixMilli(),
		Source:       SourceDsh,
		Session:      *session,
		Project:      *project,
		Model:        entry.Data.Message.Source.Model,
		Calls:        1,
		Input:        input,
		CacheRead:    cacheRead,
		CacheWrite5m: cacheWrite,
		Output:       output,
	}
	if price, ok := PriceFor(row.Model, false); ok {
		row.CostUSD = costUSD(price, input, cacheRead, cacheWrite, 0, output, 0)
	} else {
		row.Unpriced = row.Tokens()
	}
	*rows = append(*rows, row)
}
