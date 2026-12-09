package usage

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/sqlitex"
)

// readAgy reads every gen_metadata row of one Antigravity database. The file
// is opened read only and immutable: a closed conversation has no WAL files.
// A database without a gen_metadata table returns no rows and no error.
func readAgy(ctx context.Context, path string, lana bool, mtime time.Time) ([]Row, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("usage: resolve agy path %s: %w", path, err)
	}
	dsn := (&url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&immutable=1"}).String()
	db, err := sqlitex.Open(dsn)
	if err != nil {
		return nil, fmt.Errorf("usage: open agy database %s: %w", path, err)
	}
	defer func() { _ = db.Close() }()

	var haveTable int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'gen_metadata'").Scan(&haveTable); err != nil {
		return nil, fmt.Errorf("usage: read agy schema %s: %w", path, err)
	}
	if haveTable == 0 {
		return nil, nil
	}

	stepTimes := loadAgyStepTimes(ctx, db)
	session := strings.TrimSuffix(filepath.Base(path), ".db")

	rows, err := db.QueryContext(ctx, "SELECT data FROM gen_metadata")
	if err != nil {
		return nil, fmt.Errorf("usage: read agy rows %s: %w", path, err)
	}
	defer func() { _ = rows.Close() }()

	var out []Row
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, fmt.Errorf("usage: scan agy row %s: %w", path, err)
		}
		row, ok := agyRow(data, session, lana, stepTimes, mtime)
		if ok {
			out = append(out, row)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("usage: iterate agy rows %s: %w", path, err)
	}
	return out, nil
}

// loadAgyStepTimes maps a step index to the unix milliseconds of its metadata
// field 1. A missing or bad steps table means no step times, and the rows use
// the file modification time instead.
func loadAgyStepTimes(ctx context.Context, db *sql.DB) map[int64]int64 {
	times := map[int64]int64{}
	rows, err := db.QueryContext(ctx, "SELECT idx, metadata FROM steps")
	if err != nil {
		return times
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var idx int64
		var metadata []byte
		if err := rows.Scan(&idx, &metadata); err != nil {
			return times
		}
		if millis, ok := agyStepTime(metadata); ok {
			times[idx] = millis
		}
	}
	return times
}

// agyRow decodes one gen_metadata protobuf message into a row. Malformed data
// is skipped.
func agyRow(data []byte, session string, lana bool, stepTimes map[int64]int64, mtime time.Time) (Row, bool) {
	root, err := pbFields(data)
	if err != nil {
		return Row{}, false
	}
	var chat []byte
	var stepIndexes []uint64
	for _, field := range root {
		switch field.num {
		case 1:
			if field.wire == 2 {
				chat = field.data
			}
		case 2:
			switch field.wire {
			case 2:
				values, ok := pbPackedVarints(field.data)
				if !ok {
					return Row{}, false
				}
				stepIndexes = append(stepIndexes, values...)
			case 0:
				stepIndexes = append(stepIndexes, field.value)
			}
		}
	}
	if chat == nil {
		return Row{}, false
	}

	chatFields, err := pbFields(chat)
	if err != nil {
		return Row{}, false
	}
	var model string
	var input, cacheRead, reasoning, output int64
	for _, field := range chatFields {
		switch field.num {
		case 19:
			if field.wire == 2 {
				model = string(field.data)
			}
		case 4:
			if field.wire != 2 {
				continue
			}
			usageFields, err := pbFields(field.data)
			if err != nil {
				return Row{}, false
			}
			for _, usage := range usageFields {
				if usage.wire != 0 {
					continue
				}
				switch usage.num {
				case 2:
					input = int64(usage.value)
				case 5:
					cacheRead = int64(usage.value)
				case 9:
					reasoning = int64(usage.value)
				case 10:
					output = int64(usage.value)
				}
			}
		}
	}

	at := mtime
	if len(stepIndexes) > 0 {
		if millis, ok := stepTimes[int64(stepIndexes[0])]; ok {
			at = time.UnixMilli(millis)
		}
	}

	row := Row{
		Hour:      at.UTC().Truncate(time.Hour).UnixMilli(),
		Source:    SourceAgy,
		Session:   session,
		Project:   "",
		Model:     model,
		LanaHome:  lana,
		Calls:     1,
		Input:     input,
		CacheRead: cacheRead,
		Output:    output,
		Reasoning: reasoning,
	}
	if price, ok := PriceFor(model, false); ok {
		row.CostUSD = costUSD(price, input, cacheRead, 0, 0, output, reasoning)
	} else {
		row.Unpriced = row.Tokens()
	}
	return row, true
}

// agyStepTime decodes steps.metadata field 1 = {1 seconds, 2 nanos}.
func agyStepTime(metadata []byte) (int64, bool) {
	fields, err := pbFields(metadata)
	if err != nil {
		return 0, false
	}
	for _, field := range fields {
		if field.num != 1 || field.wire != 2 {
			continue
		}
		inner, err := pbFields(field.data)
		if err != nil {
			return 0, false
		}
		var seconds, nanos uint64
		found := false
		for _, part := range inner {
			if part.wire != 0 {
				continue
			}
			switch part.num {
			case 1:
				seconds = part.value
				found = true
			case 2:
				nanos = part.value
			}
		}
		if !found {
			return 0, false
		}
		return time.Unix(int64(seconds), int64(nanos)).UnixMilli(), true
	}
	return 0, false
}
