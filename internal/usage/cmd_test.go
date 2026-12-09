package usage

import (
	"path/filepath"
	"testing"
	"time"
)

type cmdFixtureUsage struct {
	InputTokens      int64   `json:"inputTokens"`
	OutputTokens     int64   `json:"outputTokens"`
	CacheReadTokens  int64   `json:"cacheReadTokens"`
	CacheWriteTokens int64   `json:"cacheWriteTokens"`
	CostUSD          float64 `json:"costUsd"`
}

func cmdSessionLine(t *testing.T, id, cwd string, at time.Time) string {
	t.Helper()
	return testJSON(t, struct {
		Type      string `json:"type"`
		ID        string `json:"id"`
		Timestamp string `json:"timestamp"`
		Cwd       string `json:"cwd"`
	}{
		Type:      "session",
		ID:        id,
		Timestamp: at.Format(time.RFC3339),
		Cwd:       cwd,
	}) + "\n"
}

func cmdMessageLine(t *testing.T, id, model string, at time.Time, usage cmdFixtureUsage) string {
	t.Helper()
	return testJSON(t, struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		Timestamp string          `json:"timestamp"`
		Model     string          `json:"model"`
		Usage     cmdFixtureUsage `json:"usage"`
	}{
		Type:      "message",
		ID:        id,
		Timestamp: at.Format(time.RFC3339),
		Model:     model,
		Usage:     usage,
	}) + "\n"
}

func TestCmdReadsMessages(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "projects")
	projectDir := filepath.Join(root, "proj-cmd")
	base := time.Now().Add(-7 * time.Hour).UTC().Truncate(time.Hour)
	path := filepath.Join(projectDir, "11111111-1111-1111-1111-111111111111.jsonl")
	checkpoints := filepath.Join(projectDir, "11111111-1111-1111-1111-111111111111.checkpoints.jsonl")

	content := cmdSessionLine(t, "cmd-session", "/Users/me/proj-cmd", base)
	content += cmdMessageLine(t, "dup", "deepseek/deepseek-v4-flash", base, cmdFixtureUsage{
		InputTokens: 19971, OutputTokens: 75, CacheReadTokens: 5376, CostUSD: 0.00225,
	})
	// Same id: the duplicate is counted once.
	content += cmdMessageLine(t, "dup", "deepseek/deepseek-v4-flash", base, cmdFixtureUsage{
		InputTokens: 500, OutputTokens: 500, CacheReadTokens: 400, CostUSD: 9,
	})
	content += cmdMessageLine(t, "priced", "deepseek-v4-flash", base, cmdFixtureUsage{
		InputTokens: 1000, OutputTokens: 50, CacheReadTokens: 100, CacheWriteTokens: 10,
	})
	writeTestFile(t, path, content)

	// A checkpoints sidecar carries a second dot before .jsonl and must be
	// ignored even though it holds countable lines.
	writeTestFile(t, checkpoints,
		cmdSessionLine(t, "checkpoint-session", "/x/checkpoint", base)+
			cmdMessageLine(t, "cp", "checkpoint-model", base, cmdFixtureUsage{
				InputTokens: 1, OutputTokens: 1, CostUSD: 1,
			}))

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Cmd: []string{root}})
	rows := store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 2 {
		t.Fatalf("calls = %d, want 2 (duplicate id once, checkpoints ignored): %+v", calls, rows)
	}

	given, ok := findRow(rows, func(r Row) bool { return r.Model == "deepseek/deepseek-v4-flash" })
	if !ok {
		t.Fatalf("costUsd row missing: %+v", rows)
	}
	if given.Session != "cmd-session" || given.Project != "proj-cmd" || given.Hour != base.UnixMilli() {
		t.Fatalf("costUsd row identity = %+v", given)
	}
	// inputTokens includes cache reads, so input is inputTokens - cacheRead.
	if given.Input != 14595 || given.CacheRead != 5376 || given.Output != 75 {
		t.Fatalf("costUsd row tokens = %+v", given)
	}
	if !given.CostGiven || !almostEqual(given.CostUSD, 0.00225) || given.Unpriced != 0 {
		t.Fatalf("costUsd row pricing = %+v", given)
	}

	priced, ok := findRow(rows, func(r Row) bool { return r.Model == "deepseek-v4-flash" })
	if !ok {
		t.Fatalf("table-priced row missing: %+v", rows)
	}
	if priced.Input != 900 || priced.CacheRead != 100 || priced.CacheWrite5m != 10 || priced.Output != 50 {
		t.Fatalf("table-priced row tokens = %+v", priced)
	}
	if priced.CostGiven || priced.Unpriced != 0 || !almostEqual(priced.CostUSD, 0.0003336) {
		t.Fatalf("table-priced row cost = %+v", priced)
	}

	if _, ok := findRow(rows, func(r Row) bool { return r.Model == "checkpoint-model" }); ok {
		t.Fatalf("checkpoints sidecar was counted: %+v", rows)
	}

	// An append is read from the saved offset, keeps the stored session and
	// project, and a repeated id stays deduped across scans.
	appendTestFile(t, path, cmdMessageLine(t, "later", "deepseek-v4-flash", base.Add(time.Hour), cmdFixtureUsage{
		InputTokens: 10, OutputTokens: 5, CostUSD: 0.5,
	}))
	appendTestFile(t, path, cmdMessageLine(t, "dup", "deepseek/deepseek-v4-flash", base.Add(time.Hour), cmdFixtureUsage{
		InputTokens: 777, OutputTokens: 777, CostUSD: 7,
	}))
	scanTestRoots(t, store, Roots{Cmd: []string{root}})
	rows = store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 3 {
		t.Fatalf("calls after growth = %d, want 3 (cross-scan duplicate once): %+v", calls, rows)
	}
	for _, row := range rows {
		if row.Session != "cmd-session" || row.Project != "proj-cmd" {
			t.Fatalf("incremental read lost session/project: %+v", row)
		}
	}
}

func TestCmdUnpricedModelCountsUnpriced(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "projects")
	base := time.Now().Add(-9 * time.Hour).UTC().Truncate(time.Hour)
	path := filepath.Join(root, "p", "22222222-2222-2222-2222-222222222222.jsonl")
	writeTestFile(t, path,
		cmdSessionLine(t, "s", "/x/proj", base)+
			cmdMessageLine(t, "u", "totally-unknown", base, cmdFixtureUsage{
				InputTokens: 100, CacheReadTokens: 40, OutputTokens: 5,
			}))

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Cmd: []string{root}})
	rows := store.rowsSnapshot()
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want 1", rows)
	}
	row := rows[0]
	if row.Input != 60 || row.CacheRead != 40 || row.Output != 5 {
		t.Fatalf("tokens = %+v", row)
	}
	if row.CostUSD != 0 || row.Unpriced != 105 {
		t.Fatalf("unpriced = %+v", row)
	}
}
