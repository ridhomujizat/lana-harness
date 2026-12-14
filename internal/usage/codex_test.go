package usage

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// copyCodexFixture writes a recorded rollout under root's
// sessions/YYYY/MM/DD/rollout-*.jsonl layout (REQ-WCX-006).
func copyCodexFixture(t *testing.T, root, fixture, name string) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "codex", fixture))
	if err != nil {
		t.Fatalf("read fixture %s: %v", fixture, err)
	}
	writeTestFile(t, filepath.Join(root, "sessions", "2026", "12", "14", name), string(data))
}

// TestCodexFixtureTokenSums covers AC-WCX-006: the recorded rollouts produce
// the expected token sums under the right session, project and model.
func TestCodexFixtureTokenSums(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "codex")
	copyCodexFixture(t, root, "tools-edit.jsonl", "rollout-2026-12-14T15-25-04-tools.jsonl")
	copyCodexFixture(t, root, "approval-cancelled.jsonl", "rollout-2026-12-14T15-24-12-approval.jsonl")

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Codex: []CodexRoot{{Dir: root}}})
	rows := store.rowsSnapshot()

	if calls := totalCalls(rows); calls != 4 {
		t.Fatalf("calls = %d, want 4: %+v", calls, rows)
	}
	if input := totalOf(rows, func(r Row) int64 { return r.Input }); input != 11744 {
		t.Fatalf("input = %d, want 11744", input)
	}
	if cacheRead := totalOf(rows, func(r Row) int64 { return r.CacheRead }); cacheRead != 65408 {
		t.Fatalf("cache read = %d, want 65408", cacheRead)
	}
	if output := totalOf(rows, func(r Row) int64 { return r.Output }); output != 264 {
		t.Fatalf("output = %d, want 264", output)
	}
	if reasoning := totalOf(rows, func(r Row) int64 { return r.Reasoning }); reasoning != 0 {
		t.Fatalf("reasoning = %d, want 0 (part of output)", reasoning)
	}

	tools, ok := findRow(rows, func(r Row) bool { return r.Session == "01a27528-3c40-7690-b179-e996ec4cbdbb" })
	if !ok {
		t.Fatalf("tools-edit session missing: %+v", rows)
	}
	if tools.Source != SourceCodex || tools.Project != "codexwork" || tools.Model != "gpt-6.2-astra" {
		t.Fatalf("tools-edit identity = %+v", tools)
	}
	if tools.Calls != 3 || tools.Input != 6689 || tools.CacheRead != 51840 || tools.Output != 195 {
		t.Fatalf("tools-edit tokens = %+v", tools)
	}
	if tools.Unpriced != tools.Tokens() || tools.CostUSD != 0 {
		t.Fatalf("tools-edit pricing = %+v", tools)
	}

	approval, ok := findRow(rows, func(r Row) bool { return r.Session == "01a27527-72a1-7c42-a542-f5c0a8e961e5" })
	if !ok {
		t.Fatalf("approval session missing: %+v", rows)
	}
	if approval.Calls != 1 || approval.Input != 5055 || approval.CacheRead != 13568 || approval.Output != 69 {
		t.Fatalf("approval tokens = %+v", approval)
	}
}

// TestCodexSymlinkedAccountCountsOnce covers the shared history of a named
// account: its sessions/ links to the owner's, so the same rollout is reachable
// from two roots and must count once, attributed to the owner root.
func TestCodexSymlinkedAccountCountsOnce(t *testing.T) {
	dir := t.TempDir()
	owner := filepath.Join(dir, "codex")
	copyCodexFixture(t, owner, "tools-edit.jsonl", "rollout-2026-12-14T15-25-04-tools.jsonl")

	account := filepath.Join(dir, "lana", "codex", "acct")
	if err := os.MkdirAll(account, 0o700); err != nil {
		t.Fatalf("mkdir account: %v", err)
	}
	if err := os.Symlink(filepath.Join(owner, "sessions"), filepath.Join(account, "sessions")); err != nil {
		t.Fatalf("symlink sessions: %v", err)
	}

	store := openTestStore(t, dir)
	// The linked account is listed first, so the owner root has to win the
	// dedupe and attribute the rollout to the built-in account.
	scanTestRoots(t, store, Roots{Codex: []CodexRoot{
		{Dir: account, Lana: true},
		{Dir: owner},
	}})
	rows := store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 3 {
		t.Fatalf("calls = %d, want 3 (duplicate root counts once): %+v", calls, rows)
	}
	for _, row := range rows {
		if row.LanaHome {
			t.Fatalf("rollout attributed to the linked account: %+v", row)
		}
	}
}

// TestCodexIncrementalAppend reads only the growth of a rollout and keeps the
// model when the appended event has no turn_context of its own.
func TestCodexIncrementalAppend(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "codex")
	base := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	path := filepath.Join(root, "sessions", "2026", "12", "14", "rollout-incremental.jsonl")

	content := codexTestLine(t, base, "session_meta", map[string]any{
		"id":  "codex-session",
		"cwd": "/Users/me/inc-proj",
	})
	content += codexTestLine(t, base, "turn_context", map[string]any{"model": "gpt-6.2-astra"})
	content += codexTestTokenCount(t, base.Add(time.Second), 1000, 400, 50, 20)
	// A token_count without info last usage (and one with a null info) is
	// skipped, not counted.
	content += codexTestLine(t, base.Add(2*time.Second), "event_msg", map[string]any{
		"type": "token_count",
		"info": map[string]any{"last_token_usage": nil},
	})
	content += codexTestLine(t, base.Add(3*time.Second), "event_msg", map[string]any{
		"type": "token_count",
		"info": nil,
	})
	writeTestFile(t, path, content)

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Codex: []CodexRoot{{Dir: root}}})
	rows := store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 1 {
		t.Fatalf("after first scan calls = %d, want 1: %+v", calls, rows)
	}
	if input := totalOf(rows, func(r Row) int64 { return r.Input }); input != 600 {
		t.Fatalf("after first scan input = %d, want 600", input)
	}

	// The second call has no turn_context; the model comes from the saved
	// file state.
	appendTestFile(t, path, codexTestTokenCount(t, base.Add(10*time.Second), 2000, 1500, 70, 0))
	scanTestRoots(t, store, Roots{Codex: []CodexRoot{{Dir: root}}})
	rows = store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 2 {
		t.Fatalf("after growth calls = %d, want 2 (the first call is not recounted): %+v", calls, rows)
	}
	if input := totalOf(rows, func(r Row) int64 { return r.Input }); input != 1100 {
		t.Fatalf("after growth input = %d, want 1100", input)
	}
	if cacheRead := totalOf(rows, func(r Row) int64 { return r.CacheRead }); cacheRead != 1900 {
		t.Fatalf("after growth cache read = %d, want 1900", cacheRead)
	}
	if output := totalOf(rows, func(r Row) int64 { return r.Output }); output != 120 {
		t.Fatalf("after growth output = %d, want 120", output)
	}
	for _, row := range rows {
		if row.Session != "codex-session" || row.Project != "inc-proj" || row.Model != "gpt-6.2-astra" {
			t.Fatalf("incremental read lost session/project/model: %+v", row)
		}
	}
}

// TestDefaultRootsCodex covers the roots builder: $CODEX_HOME else ~/.codex,
// plus every named Codex account below the Lana home (REQ-WCX-006).
func TestDefaultRootsCodex(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	lanaHome := t.TempDir()
	account := filepath.Join(lanaHome, "codex", "acct")
	if err := os.MkdirAll(account, 0o700); err != nil {
		t.Fatalf("mkdir account: %v", err)
	}

	roots := DefaultRoots("/Users/me", lanaHome)
	if len(roots.Codex) != 2 {
		t.Fatalf("codex roots = %+v, want the built-in root and one account", roots.Codex)
	}
	if roots.Codex[0] != (CodexRoot{Dir: filepath.Join("/Users/me", ".codex")}) {
		t.Fatalf("built-in root = %+v", roots.Codex[0])
	}
	if roots.Codex[1] != (CodexRoot{Dir: account, Lana: true}) {
		t.Fatalf("account root = %+v", roots.Codex[1])
	}

	t.Setenv("CODEX_HOME", "/custom/codex")
	roots = DefaultRoots("/Users/me", "")
	if len(roots.Codex) != 1 || roots.Codex[0] != (CodexRoot{Dir: "/custom/codex"}) {
		t.Fatalf("CODEX_HOME root = %+v", roots.Codex)
	}
}

// codexTestLine builds one rollout line with a top-level timestamp and type.
func codexTestLine(t *testing.T, at time.Time, typ string, payload map[string]any) string {
	t.Helper()
	return testJSON(t, map[string]any{
		"timestamp": at.Format(time.RFC3339Nano),
		"type":      typ,
		"payload":   payload,
	}) + "\n"
}

// codexTestTokenCount builds one event_msg token_count line.
func codexTestTokenCount(t *testing.T, at time.Time, input, cached, output, reasoning int64) string {
	t.Helper()
	return codexTestLine(t, at, "event_msg", map[string]any{
		"type": "token_count",
		"info": map[string]any{
			"last_token_usage": map[string]any{
				"input_tokens":            input,
				"cached_input_tokens":     cached,
				"output_tokens":           output,
				"reasoning_output_tokens": reasoning,
			},
		},
	})
}
