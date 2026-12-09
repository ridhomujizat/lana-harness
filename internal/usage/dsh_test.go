package usage

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
)

type dshFixtureUsage struct {
	InputTokens      int64 `json:"inputTokens"`
	OutputTokens     int64 `json:"outputTokens"`
	CacheReadTokens  int64 `json:"cacheReadTokens"`
	CacheWriteTokens int64 `json:"cacheWriteTokens"`
	TotalTokens      int64 `json:"totalTokens"`
}

type dshFixtureLine struct {
	Type string `json:"type"`
	Time int64  `json:"time"`
	Data struct {
		Usage   dshFixtureUsage `json:"usage"`
		Message struct {
			Source struct {
				Model string `json:"model"`
			} `json:"source"`
		} `json:"message"`
	} `json:"data"`
}

func dshSessionLine(t *testing.T, id string, createdAt time.Time, cwd string) string {
	t.Helper()
	return testJSON(t, struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		CreatedAt int64  `json:"createdAt"`
		Cwd       string `json:"cwd"`
	}{
		Type:      "session",
		ID:        id,
		CreatedAt: createdAt.UnixMilli(),
		Cwd:       cwd,
	}) + "\n"
}

func dshMessageLine(t *testing.T, at time.Time, model string, usage dshFixtureUsage) string {
	t.Helper()
	var line dshFixtureLine
	line.Type = "assistant/message"
	line.Time = at.UnixMilli()
	line.Data.Usage = usage
	line.Data.Message.Source.Model = model
	return testJSON(t, line) + "\n"
}

func writeDshTestFile(t *testing.T, path string, lines ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	var buf bytes.Buffer
	encoder, err := zstd.NewWriter(&buf)
	if err != nil {
		t.Fatalf("zstd writer: %v", err)
	}
	for _, line := range lines {
		if _, err := encoder.Write([]byte(line)); err != nil {
			t.Fatalf("zstd write: %v", err)
		}
	}
	if err := encoder.Close(); err != nil {
		t.Fatalf("zstd close: %v", err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestDshReadsCompressedMessages(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "sessions")
	base := time.Now().Add(-11 * time.Hour).UTC().Truncate(time.Hour)
	path := filepath.Join(root, "bucket", "session-abc", "session.v4.jsonl.zstd")

	writeDshTestFile(t, path,
		dshSessionLine(t, "session-s1", base, "/Users/me/proj-dsh"),
		dshMessageLine(t, base, "deepseek-flash", dshFixtureUsage{
			InputTokens: 1000, CacheReadTokens: 500, CacheWriteTokens: 20, OutputTokens: 100, TotalTokens: 1620,
		}),
		dshMessageLine(t, base.Add(time.Hour), "deepseek-flash", dshFixtureUsage{
			InputTokens: 10, OutputTokens: 5, TotalTokens: 15,
		}),
	)

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Dsh: []string{root}})
	rows := store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 2 {
		t.Fatalf("calls = %d, want 2: %+v", calls, rows)
	}

	first, ok := findRow(rows, func(r Row) bool { return r.Hour == base.UnixMilli() })
	if !ok {
		t.Fatalf("no row at %d: %+v", base.UnixMilli(), rows)
	}
	if first.Source != SourceDsh || first.Session != "s1" || first.Project != "proj-dsh" || first.Model != "deepseek-flash" {
		t.Fatalf("row identity = %+v", first)
	}
	// inputTokens excludes cache reads, so they stay separate.
	if first.Input != 1000 || first.CacheRead != 500 || first.CacheWrite5m != 20 || first.Output != 100 {
		t.Fatalf("row tokens = %+v", first)
	}
	if first.Unpriced != 0 || first.CostGiven || !almostEqual(first.CostUSD, 0.000429) {
		t.Fatalf("row pricing = %+v", first)
	}

	// An unchanged file is skipped: a second scan does not append.
	scanTestRoots(t, store, Roots{Dsh: []string{root}})
	if calls := totalCalls(store.rowsSnapshot()); calls != 2 {
		t.Fatalf("unchanged scan calls = %d, want 2", calls)
	}

	// A rewritten file replaces its rows instead of appending.
	writeDshTestFile(t, path,
		dshSessionLine(t, "session-s1", base, "/Users/me/proj-dsh"),
		dshMessageLine(t, base, "deepseek-flash", dshFixtureUsage{InputTokens: 7, OutputTokens: 3, TotalTokens: 10}),
	)
	scanTestRoots(t, store, Roots{Dsh: []string{root}})
	rows = store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 1 {
		t.Fatalf("rewrite calls = %d, want 1 (replaced): %+v", calls, rows)
	}
	if input := totalOf(rows, func(r Row) int64 { return r.Input }); input != 7 {
		t.Fatalf("rewrite input = %d, want 7", input)
	}

	// A corrupt file keeps its previous rows.
	if err := os.WriteFile(path, []byte("not a zstd stream"), 0o600); err != nil {
		t.Fatalf("write corrupt file: %v", err)
	}
	scanTestRoots(t, store, Roots{Dsh: []string{root}})
	rows = store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 1 {
		t.Fatalf("corrupt file dropped old rows: %+v", rows)
	}
	if input := totalOf(rows, func(r Row) int64 { return r.Input }); input != 7 {
		t.Fatalf("corrupt file old input = %d, want 7", input)
	}
}
