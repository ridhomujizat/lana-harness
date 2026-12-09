package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestIndexRoundTripRestoresDashboard(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "projects")
	base := time.Now().Add(-20 * time.Hour).UTC().Truncate(time.Hour)
	writeTestFile(t, filepath.Join(root, "p", "s.jsonl"),
		claudeAssistant(t, "round-trip", "", "s", "/x/proj", "claude-opus-4-6", base, &claudeFixtureUsage{
			InputTokens: 1000, OutputTokens: 100,
		}))
	indexPath := filepath.Join(dir, "usage", "index.json")

	store, err := Open(indexPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	scanTestRoots(t, store, Roots{Claude: []string{root}})

	progress := store.Progress()
	if progress.Running || progress.FilesTotal != 1 || progress.FilesDone != 1 || progress.FinishedAt == 0 {
		t.Fatalf("progress = %+v", progress)
	}

	query := Query{Range: "30d", Now: time.Now(), Loc: time.UTC}
	first := store.Dashboard(query, nil)
	if first.Totals.Tokens != 1100 || first.Totals.Sessions != 1 {
		t.Fatalf("first dashboard = %+v", first.Totals)
	}

	info, err := os.Stat(indexPath)
	if err != nil {
		t.Fatalf("stat index: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("index mode = %o, want 600", perm)
	}

	reloaded, err := Open(indexPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	second := reloaded.Dashboard(query, nil)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("reloaded dashboard differs:\nfirst  %+v\nsecond %+v", first, second)
	}
}

func TestIndexCorruptStartsEmptyThenScanOverwrites(t *testing.T) {
	dir := t.TempDir()
	indexPath := filepath.Join(dir, "usage", "index.json")
	writeTestFile(t, indexPath, "{not json")

	store, err := Open(indexPath)
	if err != nil {
		t.Fatalf("Open corrupt index returned error: %v", err)
	}
	if rows := store.rowsSnapshot(); len(rows) != 0 {
		t.Fatalf("corrupt store rows = %+v, want none", rows)
	}

	root := filepath.Join(dir, "projects")
	base := time.Now().Add(-22 * time.Hour).UTC().Truncate(time.Hour)
	writeTestFile(t, filepath.Join(root, "p", "s.jsonl"),
		claudeAssistant(t, "after-corrupt", "", "s", "/x/proj", "claude-opus-4-6", base, &claudeFixtureUsage{InputTokens: 5}))
	scanTestRoots(t, store, Roots{Claude: []string{root}})

	data, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	var doc indexFile
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("index is not valid JSON after scan: %v", err)
	}
	if doc.Version != indexVersion || len(doc.Files) != 1 {
		t.Fatalf("index doc = %+v", doc)
	}
}

func TestSetRouterRowsReplacesSince(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	now := time.Now().UnixMilli()
	oldHour := now - int64(72*time.Hour/time.Millisecond)
	midHour := now - int64(48*time.Hour/time.Millisecond)
	newHour := now - int64(time.Hour/time.Millisecond)

	store.SetRouterRows([]Row{
		{Hour: oldHour, Source: SourceLana, Session: "old", Calls: 1, Input: 1},
		{Hour: midHour, Source: SourceLana, Session: "mid", Calls: 1, Input: 2},
	}, 0)

	store.SetRouterRows([]Row{
		{Hour: newHour, Session: "new", Calls: 1, Input: 3},
		{Hour: newHour + hourMS, Session: "forced", Calls: 1},
	}, midHour)

	rows := store.rowsSnapshot()
	if _, ok := findRow(rows, func(r Row) bool { return r.Session == "old" }); !ok {
		t.Fatalf("old lana row was dropped: %+v", rows)
	}
	if _, ok := findRow(rows, func(r Row) bool { return r.Session == "mid" }); ok {
		t.Fatalf("row at since was not replaced: %+v", rows)
	}
	forced, ok := findRow(rows, func(r Row) bool { return r.Session == "forced" })
	if !ok || forced.Source != SourceLana {
		t.Fatalf("forced source row = %+v, ok = %v", forced, ok)
	}

	reloaded, err := Open(store.path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	persisted := reloaded.rowsSnapshot()
	if !reflect.DeepEqual(rows, persisted) {
		t.Fatalf("router rows not persisted:\nrows      %+v\npersisted %+v", rows, persisted)
	}
}

func TestScanSecondCallReturnsImmediately(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	store.mu.Lock()
	store.scanning = true
	store.mu.Unlock()

	if err := store.Scan(context.Background(), Roots{Claude: []string{"ignored"}}); err != nil {
		t.Fatalf("second Scan returned %v, want nil", err)
	}
	store.mu.Lock()
	stillScanning := store.scanning
	store.scanning = false
	store.mu.Unlock()
	if !stillScanning {
		t.Fatal("a nested Scan cleared the running scan guard")
	}
}

func TestScanCancelReturnsContextError(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := store.Scan(ctx, Roots{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Scan error = %v, want context.Canceled", err)
	}
	if progress := store.Progress(); progress.Running {
		t.Fatalf("progress still running: %+v", progress)
	}
}

func TestScanAndDashboardConcurrent(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "projects")
	base := time.Now().Add(-30 * time.Hour).UTC().Truncate(time.Hour)
	for i := 0; i < 10; i++ {
		writeTestFile(t,
			filepath.Join(root, fmt.Sprintf("p-%d", i), "s.jsonl"),
			claudeAssistant(t, fmt.Sprintf("id-%d", i), "", "s", "/x/proj", "claude-opus-4-6", base, &claudeFixtureUsage{InputTokens: int64(i + 1)}))
	}
	store := openTestStore(t, dir)

	var wait sync.WaitGroup
	wait.Add(1)
	go func() {
		defer wait.Done()
		if err := store.Scan(context.Background(), Roots{Claude: []string{root}}); err != nil {
			t.Errorf("Scan: %v", err)
		}
	}()
	for i := 0; i < 100; i++ {
		_ = store.Dashboard(Query{Range: "30d", Now: time.Now(), Loc: time.UTC}, nil)
		_ = store.Progress()
	}
	wait.Wait()
	if calls := totalCalls(store.rowsSnapshot()); calls != 10 {
		t.Fatalf("calls = %d, want 10", calls)
	}
}

// TestOpenVersion1KeepsFilesDropsRouter covers REQ-USG-016: a version-1 index
// keeps its history-file rows, drops its router rows and cursor, and the next
// save writes version 2.
func TestOpenVersion1KeepsFilesDropsRouter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "usage", "index.json")
	hour := time.Now().UTC().Truncate(time.Hour).UnixMilli()
	body := fmt.Sprintf(`{"version":1,"files":[{"path":"/x/s.jsonl","kind":"claude","size":10,"mtime_ns":5,"rows":[{"h":%d,"src":"claude","s":"kept","n":1,"i":7}]}],"router":[{"h":%d,"src":"lana","s":"router","n":1,"i":9}],"router_cursor":500}`, hour, hour)
	writeTestFile(t, path, body)

	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	rows := store.rowsSnapshot()
	if len(rows) != 1 || rows[0].Session != "kept" {
		t.Fatalf("rows = %+v, want the history-file row kept", rows)
	}
	if cursor := store.RouterCursor(); cursor != 0 {
		t.Fatalf("cursor = %d, want 0", cursor)
	}

	store.AddRouterRows(nil, 0)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	var doc indexFile
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("index is not valid JSON after save: %v", err)
	}
	if doc.Version != 2 || len(doc.Router) != 0 {
		t.Fatalf("index doc = %+v, want version 2 and no router rows", doc)
	}
}

// TestOpenUnknownVersionStartsEmpty covers a version other than 1 or the
// current one: the store starts empty.
func TestOpenUnknownVersionStartsEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "usage", "index.json")
	hour := time.Now().UTC().Truncate(time.Hour).UnixMilli()
	body := fmt.Sprintf(`{"version":99,"files":[{"path":"/x/s.jsonl","kind":"claude","rows":[{"h":%d,"src":"claude","s":"kept","n":1}]}],"router":[{"h":%d,"src":"lana","s":"router","n":1}]}`, hour, hour)
	writeTestFile(t, path, body)

	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if rows := store.rowsSnapshot(); len(rows) != 0 {
		t.Fatalf("rows = %+v, want none", rows)
	}
}

func TestSaveDropsRowsOlderThanRetention(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	now := time.Now()
	oldHour := now.AddDate(0, 0, -401).UnixMilli()
	recentHour := now.Add(-time.Hour).UnixMilli()
	store.SetRouterRows([]Row{
		{Hour: oldHour, Source: SourceLana, Session: "expired", Calls: 1},
		{Hour: recentHour, Source: SourceLana, Session: "kept", Calls: 1},
	}, 0)

	rows := store.rowsSnapshot()
	if _, ok := findRow(rows, func(r Row) bool { return r.Session == "expired" }); ok {
		t.Fatalf("expired row was kept: %+v", rows)
	}
	if _, ok := findRow(rows, func(r Row) bool { return r.Session == "kept" }); !ok {
		t.Fatalf("recent row was dropped: %+v", rows)
	}

	data, err := os.ReadFile(store.path)
	if err != nil {
		t.Fatalf("read index: %v", err)
	}
	if strings.Contains(string(data), "expired") {
		t.Fatalf("expired row persisted: %s", data)
	}
}
