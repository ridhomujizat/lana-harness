package usage

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// TestAddRouterRowsMergesByKey covers REQ-USG-004: rows of the same hour,
// session, project and model are summed, and rows of another key are kept.
func TestAddRouterRowsMergesByKey(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	hour := time.Now().UTC().Truncate(time.Hour).UnixMilli()

	store.AddRouterRows([]Row{
		{Hour: hour, Session: "s1", Project: "agent", Model: "m", Calls: 1, Input: 10, Output: 1, CostUSD: 0.5},
		{Hour: hour, Session: "s2", Project: "agent", Model: "m", Calls: 1, Input: 20},
	}, 3)
	store.AddRouterRows([]Row{
		{Hour: hour, Session: "s1", Project: "agent", Model: "m", Calls: 1, Input: 5, Output: 2, CostUSD: 0.25},
	}, 7)

	rows := store.rowsSnapshot()
	if len(rows) != 2 {
		t.Fatalf("rows = %+v, want two aggregated rows", rows)
	}
	merged, ok := findRow(rows, func(r Row) bool { return r.Session == "s1" })
	if !ok {
		t.Fatalf("s1 row missing: %+v", rows)
	}
	if merged.Calls != 2 || merged.Input != 15 || merged.Output != 3 || merged.CostUSD != 0.75 {
		t.Fatalf("s1 row = %+v, want calls 2, input 15, output 3, cost 0.75", merged)
	}
	if merged.Source != SourceLana {
		t.Fatalf("s1 source = %q, want %q", merged.Source, SourceLana)
	}
	if _, ok := findRow(rows, func(r Row) bool { return r.Session == "s2" }); !ok {
		t.Fatalf("s2 row missing: %+v", rows)
	}
	if cursor := store.RouterCursor(); cursor != 7 {
		t.Fatalf("cursor = %d, want 7", cursor)
	}
}

// TestAddRouterRowsCursorIsMonotonic covers that a lower cursor never moves the
// stored cursor back.
func TestAddRouterRowsCursorIsMonotonic(t *testing.T) {
	store := openTestStore(t, t.TempDir())
	store.AddRouterRows(nil, 10)
	if cursor := store.RouterCursor(); cursor != 10 {
		t.Fatalf("cursor = %d, want 10", cursor)
	}
	store.AddRouterRows(nil, 4)
	if cursor := store.RouterCursor(); cursor != 10 {
		t.Fatalf("cursor moved back to %d", cursor)
	}
	store.AddRouterRows(nil, 12)
	if cursor := store.RouterCursor(); cursor != 12 {
		t.Fatalf("cursor = %d, want 12", cursor)
	}
}

// TestRouterCursorPersistsAcrossReload covers the router rows and the cursor
// surviving a reopen of the index.
func TestRouterCursorPersistsAcrossReload(t *testing.T) {
	dir := t.TempDir()
	store := openTestStore(t, dir)
	hour := time.Now().UTC().Truncate(time.Hour).UnixMilli()
	store.AddRouterRows([]Row{{Hour: hour, Session: "s1", Project: "agent", Model: "m", Calls: 1, Input: 3}}, 21)

	reloaded, err := Open(store.path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if cursor := reloaded.RouterCursor(); cursor != 21 {
		t.Fatalf("cursor after reload = %d, want 21", cursor)
	}
	rows := reloaded.rowsSnapshot()
	if len(rows) != 1 || rows[0].Input != 3 || rows[0].Source != SourceLana {
		t.Fatalf("rows after reload = %+v", rows)
	}
}

// TestOpenVersion1DropsRouter covers REQ-USG-016: a version-1 index drops its
// router rows and cursor so the router records fold again, and only keeps its
// history-file rows (none here).
func TestOpenVersion1DropsRouter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "usage", "index.json")
	hour := time.Now().UTC().Truncate(time.Hour).UnixMilli()
	body := `{"version":1,"files":[],"router":[{"h":` + strconv.FormatInt(hour, 10) + `,"src":"lana","s":"old","n":1,"i":9}],"router_cursor":500}`
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if cursor := store.RouterCursor(); cursor != 0 {
		t.Fatalf("cursor = %d, want 0", cursor)
	}
	if rows := store.rowsSnapshot(); len(rows) != 0 {
		t.Fatalf("rows = %+v, want the router rows dropped", rows)
	}
}
