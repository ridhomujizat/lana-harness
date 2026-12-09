package usage

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type ompFixtureMessage struct {
	Role     string         `json:"role"`
	Model    string         `json:"model,omitempty"`
	Provider string         `json:"provider,omitempty"`
	Usage    *ompFixtureUse `json:"usage,omitempty"`
}

type ompFixtureUse struct {
	Input       int64           `json:"input"`
	CacheRead   int64           `json:"cacheRead"`
	CacheWrite  int64           `json:"cacheWrite"`
	Output      int64           `json:"output"`
	TotalTokens int64           `json:"totalTokens"`
	Cost        *ompFixtureCost `json:"cost,omitempty"`
}

type ompFixtureCost struct {
	Total float64 `json:"total"`
}

func ompMessage(t *testing.T, at time.Time, message ompFixtureMessage) string {
	t.Helper()
	return testJSON(t, struct {
		Type      string            `json:"type"`
		Timestamp string            `json:"timestamp"`
		Message   ompFixtureMessage `json:"message"`
	}{
		Type:      "message",
		Timestamp: at.Format(time.RFC3339),
		Message:   message,
	}) + "\n"
}

func TestOMPReadsAssistantMessages(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "sessions")
	base := time.Now().Add(-12 * time.Hour).UTC().Truncate(time.Hour)
	path := filepath.Join(root, "project-dir", "session-file.jsonl")

	sessionLine := testJSON(t, struct {
		Type string `json:"type"`
		ID   string `json:"id"`
		Cwd  string `json:"cwd"`
	}{Type: "session", ID: "omp-session", Cwd: "/Users/me/proj-omp"}) + "\n"

	message := ompMessage(t, base, ompFixtureMessage{
		Role:     "assistant",
		Model:    "claude-opus-5-5",
		Provider: "anthropic",
		Usage: &ompFixtureUse{
			Input: 100, CacheRead: 20, CacheWrite: 5, Output: 10,
			TotalTokens: 135, Cost: &ompFixtureCost{Total: 0.5},
		},
	})
	user := ompMessage(t, base, ompFixtureMessage{Role: "user"})
	zero := ompMessage(t, base, ompFixtureMessage{
		Role:  "assistant",
		Model: "claude-opus-5-5",
		Usage: &ompFixtureUse{Input: 3, TotalTokens: 0},
	})
	writeTestFile(t, path, sessionLine+message+user+zero)

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{OMP: []string{root}})
	rows := store.rowsSnapshot()
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want 1", rows)
	}
	row := rows[0]
	if row.Source != SourceOMP || row.Session != "omp-session" || row.Project != "proj-omp" {
		t.Fatalf("row identity = %+v", row)
	}
	if row.Model != "anthropic/claude-opus-5-5" {
		t.Fatalf("model = %q", row.Model)
	}
	if row.Input != 100 || row.CacheRead != 20 || row.CacheWrite5m != 5 || row.Output != 10 {
		t.Fatalf("tokens = %+v", row)
	}
	if row.CostUSD != 0.5 || row.Unpriced != 0 || row.Fast {
		t.Fatalf("cost/flags = %+v", row)
	}
	if row.Hour != base.UnixMilli() || row.Calls != 1 {
		t.Fatalf("hour/calls = %+v", row)
	}

	// An incremental read does not see the session line again, so it must
	// keep the stored session and project.
	appendTestFile(t, path, ompMessage(t, base.Add(time.Hour), ompFixtureMessage{
		Role:     "assistant",
		Model:    "claude-opus-5-5",
		Provider: "anthropic",
		Usage: &ompFixtureUse{
			Input: 7, Output: 3, TotalTokens: 10, Cost: &ompFixtureCost{Total: 0.25},
		},
	}))
	scanTestRoots(t, store, Roots{OMP: []string{root}})
	rows = store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 2 {
		t.Fatalf("calls after growth = %d, want 2", calls)
	}
	for _, row := range rows {
		if row.Session != "omp-session" || row.Project != "proj-omp" {
			t.Fatalf("incremental row lost session/project: %+v", row)
		}
	}
	if cost := totalOf(rows, func(r Row) int64 { return int64(r.CostUSD * 1000) }); cost != 750 {
		t.Fatalf("cost millis = %d, want 750", cost)
	}
}

func TestOMPFallsBackToFileNameWithoutSessionLine(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "sessions")
	base := time.Now().Add(-14 * time.Hour).UTC().Truncate(time.Hour)
	path := filepath.Join(root, "dir", "fallback-name.jsonl")
	writeTestFile(t, path, ompMessage(t, base, ompFixtureMessage{
		Role:  "assistant",
		Model: "some-model",
		Usage: &ompFixtureUse{Input: 1, Output: 1, TotalTokens: 2},
	}))

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{OMP: []string{root}})
	rows := store.rowsSnapshot()
	if len(rows) != 1 || rows[0].Session != "fallback-name" || rows[0].Project != "" {
		t.Fatalf("rows = %+v, want session fallback-name", rows)
	}
}

func TestOMPAcceptsNumericTimestamp(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "sessions")
	base := time.Now().Add(-15 * time.Hour).UTC().Truncate(time.Hour)
	path := filepath.Join(root, "dir", "numeric.jsonl")
	line := `{"type":"message","timestamp":` + testJSON(t, base.UnixMilli()) + `,"message":{"role":"assistant","model":"m","usage":{"input":1,"totalTokens":1}}}` + "\n"
	writeTestFile(t, path, line)

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{OMP: []string{root}})
	rows := store.rowsSnapshot()
	if len(rows) != 1 || rows[0].Hour != base.UnixMilli() {
		t.Fatalf("rows = %+v, want hour %d", rows, base.UnixMilli())
	}
	if strings.TrimSpace(rows[0].Model) != "m" {
		t.Fatalf("model = %q", rows[0].Model)
	}
}
