package usage

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type claudeFixture struct {
	Type      string               `json:"type"`
	Timestamp string               `json:"timestamp,omitempty"`
	SessionID string               `json:"sessionId,omitempty"`
	RequestID string               `json:"requestId,omitempty"`
	Cwd       string               `json:"cwd,omitempty"`
	Message   claudeFixtureMessage `json:"message"`
}

type claudeFixtureMessage struct {
	ID    string              `json:"id,omitempty"`
	Model string              `json:"model,omitempty"`
	Usage *claudeFixtureUsage `json:"usage,omitempty"`
}

type claudeFixtureUsage struct {
	InputTokens              int64               `json:"input_tokens"`
	CacheReadInputTokens     int64               `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64               `json:"cache_creation_input_tokens,omitempty"`
	CacheCreation            *claudeFixtureCache `json:"cache_creation,omitempty"`
	OutputTokens             int64               `json:"output_tokens"`
	Speed                    string              `json:"speed,omitempty"`
}

type claudeFixtureCache struct {
	Ephemeral5mInputTokens int64 `json:"ephemeral_5m_input_tokens"`
	Ephemeral1hInputTokens int64 `json:"ephemeral_1h_input_tokens"`
}

func claudeAssistant(t *testing.T, id, requestID, session, cwd, model string, at time.Time, usage *claudeFixtureUsage) string {
	t.Helper()
	return testJSON(t, claudeFixture{
		Type:      "assistant",
		Timestamp: at.Format(time.RFC3339),
		SessionID: session,
		RequestID: requestID,
		Cwd:       cwd,
		Message:   claudeFixtureMessage{ID: id, Model: model, Usage: usage},
	}) + "\n"
}

func TestClaudeCountsDedupedAssistantLines(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "projects")
	projectDir := filepath.Join(root, "proj-encoded")
	base := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Hour)
	sessionPath := filepath.Join(projectDir, "sess-1.jsonl")

	usage := &claudeFixtureUsage{
		InputTokens:          100,
		CacheReadInputTokens: 10,
		CacheCreation: &claudeFixtureCache{
			Ephemeral5mInputTokens: 7,
			Ephemeral1hInputTokens: 2,
		},
		OutputTokens: 20,
	}
	var content strings.Builder
	for i := 0; i < 3; i++ {
		content.WriteString(claudeAssistant(t, "msg-1", "req-1", "sess-1", "/Users/me/proj", "claude-opus-4-6", base, usage))
	}
	content.WriteString(testJSON(t, claudeFixture{
		Type: "user", Timestamp: base.Format(time.RFC3339), SessionID: "sess-1", Cwd: "/Users/me/proj",
		Message: claudeFixtureMessage{Usage: &claudeFixtureUsage{InputTokens: 1000, OutputTokens: 1000}},
	}) + "\n")
	content.WriteString(claudeAssistant(t, "synthetic-1", "", "sess-1", "/Users/me/proj", "<synthetic>", base, usage))
	content.WriteString(testJSON(t, claudeFixture{
		Type: "assistant", Timestamp: base.Format(time.RFC3339), SessionID: "sess-1", Cwd: "/Users/me/proj",
		Message: claudeFixtureMessage{ID: "no-usage", Model: "claude-opus-4-6"},
	}) + "\n")
	content.WriteString(claudeAssistant(t, "msg-3", "", "sess-1", "/Users/me/proj", "claude-opus-4-6", base.Add(time.Hour), &claudeFixtureUsage{
		InputTokens: 1, CacheCreationInputTokens: 9, OutputTokens: 2,
	}))
	// A trailing line without a newline must not count or be consumed.
	content.WriteString(strings.TrimSuffix(claudeAssistant(t, "msg-2", "", "sess-1", "/Users/me/proj", "claude-opus-4-6", base, &claudeFixtureUsage{
		InputTokens: 999, OutputTokens: 999,
	}), "\n"))
	writeTestFile(t, sessionPath, content.String())

	subagentPath := filepath.Join(projectDir, "sess-1", "subagents", "agent-1.jsonl")
	writeTestFile(t, subagentPath, claudeAssistant(t, "sub-1", "", "sess-1", "/Users/me/proj", "claude-opus-4-6", base, &claudeFixtureUsage{
		InputTokens: 50, OutputTokens: 5,
	}))

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Claude: []string{root}})
	rows := store.rowsSnapshot()

	if calls := totalCalls(rows); calls != 3 {
		t.Fatalf("calls = %d, want 3 (msg-1 counted once, msg-3, sub-1): %+v", calls, rows)
	}
	if input := totalOf(rows, func(r Row) int64 { return r.Input }); input != 151 {
		t.Fatalf("input = %d, want 151 (partial and skipped lines must not count)", input)
	}
	if writes5m := totalOf(rows, func(r Row) int64 { return r.CacheWrite5m }); writes5m != 16 {
		t.Fatalf("cache_write_5m = %d, want 16 (7 from cache_creation plus 9 fallback)", writes5m)
	}
	if writes1h := totalOf(rows, func(r Row) int64 { return r.CacheWrite1h }); writes1h != 2 {
		t.Fatalf("cache_write_1h = %d, want 2", writes1h)
	}

	// The session file and the subagent file each aggregate their own rows;
	// the dashboard folds them together. Sum the two here.
	var first Row
	found := false
	for _, row := range rows {
		if row.Hour != base.UnixMilli() {
			continue
		}
		if row.Session != "sess-1" || row.Project != "proj" || row.Model != "claude-opus-4-6" {
			t.Fatalf("row identity = %+v", row)
		}
		found = true
		first.Calls += row.Calls
		first.Input += row.Input
		first.CacheRead += row.CacheRead
		first.CacheWrite5m += row.CacheWrite5m
		first.CacheWrite1h += row.CacheWrite1h
		first.Output += row.Output
		first.CostUSD += row.CostUSD
	}
	if !found {
		t.Fatalf("no row at %d: %+v", base.UnixMilli(), rows)
	}
	if first.Calls != 2 || first.Input != 150 || first.CacheRead != 10 || first.CacheWrite5m != 7 || first.CacheWrite1h != 2 || first.Output != 25 {
		t.Fatalf("aggregated row = %+v", first)
	}
	wantCost := (100*5 + 10*0.5 + 7*6.25 + 2*10 + 20*25 + 50*5 + 5*25) / 1e6
	if math.Abs(first.CostUSD-wantCost) > 1e-12 {
		t.Fatalf("cost = %v, want %v", first.CostUSD, wantCost)
	}
	if first.Fast || first.LanaHome || first.Unpriced != 0 {
		t.Fatalf("flags = %+v", first)
	}
}

func TestClaudeFastAndUnpricedModels(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "projects")
	base := time.Now().Add(-4 * time.Hour).UTC().Truncate(time.Hour)
	path := filepath.Join(root, "p", "s.jsonl")
	var content strings.Builder
	content.WriteString(claudeAssistant(t, "fast-1", "", "s", "/x/proj", "claude-opus-5-5", base, &claudeFixtureUsage{
		InputTokens: 1_000_000, OutputTokens: 1_000_000, Speed: "fast",
	}))
	content.WriteString(claudeAssistant(t, "unknown-1", "", "s", "/x/proj", "totally-unknown", base, &claudeFixtureUsage{
		InputTokens: 10, OutputTokens: 5,
	}))
	writeTestFile(t, path, content.String())

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Claude: []string{root}})
	rows := store.rowsSnapshot()

	fast, ok := findRow(rows, func(r Row) bool { return r.Model == "claude-opus-5-5" })
	if !ok || !fast.Fast {
		t.Fatalf("fast row = %+v, ok = %v", fast, ok)
	}
	// Opus 5.5 is 4/20 in standard mode and 8/40 fast.
	if math.Abs(fast.CostUSD-48) > 1e-12 {
		t.Fatalf("fast cost = %v, want 48", fast.CostUSD)
	}
	unknown, ok := findRow(rows, func(r Row) bool { return r.Model == "totally-unknown" })
	if !ok {
		t.Fatalf("no unknown row: %+v", rows)
	}
	if unknown.CostUSD != 0 || unknown.Unpriced != 15 {
		t.Fatalf("unknown row = %+v", unknown)
	}
}

func TestClaudeScanGrowthAndPartialLine(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "projects")
	base := time.Now().Add(-6 * time.Hour).UTC().Truncate(time.Hour)
	path := filepath.Join(root, "p", "s.jsonl")

	lineA := claudeAssistant(t, "a", "", "s", "/x/proj", "claude-opus-4-6", base, &claudeFixtureUsage{InputTokens: 10})
	lineB := claudeAssistant(t, "b", "", "s", "/x/proj", "claude-opus-4-6", base.Add(time.Hour), &claudeFixtureUsage{InputTokens: 20})
	lineC := claudeAssistant(t, "c", "", "s", "/x/proj", "claude-opus-4-6", base.Add(2*time.Hour), &claudeFixtureUsage{InputTokens: 30})
	writeTestFile(t, path, lineA+strings.TrimSuffix(lineB, "\n"))

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Claude: []string{root}})
	if calls := totalCalls(store.rowsSnapshot()); calls != 1 {
		t.Fatalf("after first scan calls = %d, want 1", calls)
	}

	appendTestFile(t, path, "\n")
	scanTestRoots(t, store, Roots{Claude: []string{root}})
	if calls := totalCalls(store.rowsSnapshot()); calls != 2 {
		t.Fatalf("after completing the partial line calls = %d, want 2", calls)
	}

	appendTestFile(t, path, lineC)
	scanTestRoots(t, store, Roots{Claude: []string{root}})
	rows := store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 3 {
		t.Fatalf("after growth calls = %d, want 3", calls)
	}
	if input := totalOf(rows, func(r Row) int64 { return r.Input }); input != 60 {
		t.Fatalf("input = %d, want 60", input)
	}
}

func TestClaudeShrinkReplacesRows(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "projects")
	base := time.Now().Add(-8 * time.Hour).UTC().Truncate(time.Hour)
	path := filepath.Join(root, "p", "s.jsonl")

	var content strings.Builder
	for i := 0; i < 3; i++ {
		content.WriteString(claudeAssistant(t, "old-"+string(rune('a'+i)), "", "s", "/x/proj", "claude-opus-4-6", base.Add(time.Duration(i)*time.Hour), &claudeFixtureUsage{InputTokens: 100}))
	}
	writeTestFile(t, path, content.String())

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Claude: []string{root}})
	if calls := totalCalls(store.rowsSnapshot()); calls != 3 {
		t.Fatalf("initial calls = %d, want 3", calls)
	}

	writeTestFile(t, path, claudeAssistant(t, "new", "", "s", "/x/proj", "claude-opus-4-6", base, &claudeFixtureUsage{InputTokens: 7}))
	scanTestRoots(t, store, Roots{Claude: []string{root}})
	rows := store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 1 {
		t.Fatalf("after shrink calls = %d, want 1: %+v", calls, rows)
	}
	if input := totalOf(rows, func(r Row) int64 { return r.Input }); input != 7 {
		t.Fatalf("after shrink input = %d, want 7", input)
	}
}

func TestClaudeCrossScanDedupe(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "projects")
	base := time.Now().Add(-10 * time.Hour).UTC().Truncate(time.Hour)
	path := filepath.Join(root, "p", "s.jsonl")
	writeTestFile(t, path, claudeAssistant(t, "shared", "", "s", "/x/proj", "claude-opus-4-6", base, &claudeFixtureUsage{InputTokens: 10}))

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Claude: []string{root}})

	appendTestFile(t, path, claudeAssistant(t, "shared", "", "s", "/x/proj", "claude-opus-4-6", base, &claudeFixtureUsage{InputTokens: 99}))
	scanTestRoots(t, store, Roots{Claude: []string{root}})
	rows := store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 1 {
		t.Fatalf("calls = %d, want 1 (cross-scan dedupe)", calls)
	}
	if input := totalOf(rows, func(r Row) int64 { return r.Input }); input != 10 {
		t.Fatalf("input = %d, want 10", input)
	}
}

func TestClaudeMissingRootIsSkipped(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Claude: []string{filepath.Join(dir, "does-not-exist")}})
	if rows := store.rowsSnapshot(); len(rows) != 0 {
		t.Fatalf("rows = %+v, want none", rows)
	}
	if _, err := os.Stat(filepath.Join(dir, "usage", "index.json")); err != nil {
		t.Fatalf("index not saved: %v", err)
	}
}
