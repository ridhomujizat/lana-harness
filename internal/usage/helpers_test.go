package usage

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func appendTestFile(t *testing.T, path, content string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.WriteString(content); err != nil {
		t.Fatalf("append %s: %v", path, err)
	}
}

func testJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	return string(data)
}

func openTestStore(t *testing.T, dir string) *Store {
	t.Helper()
	store, err := Open(filepath.Join(dir, "usage", "index.json"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return store
}

func scanTestRoots(t *testing.T, store *Store, roots Roots) {
	t.Helper()
	if err := store.Scan(context.Background(), roots); err != nil {
		t.Fatalf("Scan: %v", err)
	}
}

func totalCalls(rows []Row) int64 {
	var calls int64
	for _, row := range rows {
		calls += row.Calls
	}
	return calls
}

func totalOf(rows []Row, pick func(Row) int64) int64 {
	var total int64
	for _, row := range rows {
		total += pick(row)
	}
	return total
}

func findRow(rows []Row, match func(Row) bool) (Row, bool) {
	for _, row := range rows {
		if match(row) {
			return row, true
		}
	}
	return Row{}, false
}
