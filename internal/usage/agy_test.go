package usage

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func pbTestVarint(value uint64) []byte {
	var out []byte
	for value >= 0x80 {
		out = append(out, byte(value&0x7f)|0x80)
		value >>= 7
	}
	return append(out, byte(value))
}

func pbTestKey(number, wire int) []byte {
	return pbTestVarint(uint64(number<<3 | wire))
}

func pbTestUint(number int, value uint64) []byte {
	return append(pbTestKey(number, 0), pbTestVarint(value)...)
}

func pbTestBytes(number int, data []byte) []byte {
	out := append(pbTestKey(number, 2), pbTestVarint(uint64(len(data)))...)
	return append(out, data...)
}

func agyTestUsage(input, cacheRead, reasoning, output uint64) []byte {
	var usage []byte
	usage = append(usage, pbTestUint(1, 1320)...) // model enum, never tokens
	usage = append(usage, pbTestUint(2, input)...)
	usage = append(usage, pbTestUint(5, cacheRead)...)
	usage = append(usage, pbTestUint(9, reasoning)...)
	usage = append(usage, pbTestUint(10, output)...)
	return usage
}

func agyTestChat(model string, usage []byte) []byte {
	var chat []byte
	chat = append(chat, pbTestBytes(4, usage)...)
	chat = append(chat, pbTestBytes(19, []byte(model))...)
	return chat
}

func agyTestRoot(chat, stepField []byte) []byte {
	return append(pbTestBytes(1, chat), stepField...)
}

func agyTestPackedSteps(steps ...uint64) []byte {
	var packed []byte
	for _, step := range steps {
		packed = append(packed, pbTestVarint(step)...)
	}
	return pbTestBytes(2, packed)
}

func agyTestStepMetadata(at time.Time) []byte {
	inner := append(pbTestUint(1, uint64(at.Unix())), pbTestUint(2, uint64(at.Nanosecond()))...)
	return pbTestBytes(1, inner)
}

func agyTestDB(t *testing.T, path string, statements ...string) *sql.DB {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatalf("open fixture db: %v", err)
	}
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("exec %q: %v", statement, err)
		}
	}
	return db
}

func TestAgyReadsProtobufRows(t *testing.T) {
	dir := t.TempDir()
	agyDir := filepath.Join(dir, "antigravity")
	stepTime := time.Now().Add(-5 * time.Hour).UTC().Truncate(time.Minute)
	mtime := time.Now().Add(-27 * time.Hour).UTC().Truncate(time.Hour)
	dbPath := filepath.Join(agyDir, "conversation-1.db")

	db := agyTestDB(t, dbPath,
		"CREATE TABLE gen_metadata (idx integer primary key, data blob, size integer)",
		"CREATE TABLE steps (idx integer primary key, metadata blob)",
	)
	if _, err := db.Exec("INSERT INTO steps(idx, metadata) VALUES(1, ?)", agyTestStepMetadata(stepTime)); err != nil {
		t.Fatalf("insert step: %v", err)
	}
	insert := func(idx int, data []byte) {
		t.Helper()
		if _, err := db.Exec("INSERT INTO gen_metadata(idx, data, size) VALUES(?, ?, ?)", idx, data, len(data)); err != nil {
			t.Fatalf("insert gen_metadata %d: %v", idx, err)
		}
	}
	insert(1, agyTestRoot(agyTestChat("gemini-test", agyTestUsage(100, 20, 3, 7)), agyTestPackedSteps(1)))
	insert(2, agyTestRoot(agyTestChat("gemini-test", agyTestUsage(10, 0, 0, 5)), nil))
	insert(3, []byte{0xff}) // truncated varint: malformed, skipped
	insert(4, agyTestRoot(agyTestChat("gemini-unpacked", agyTestUsage(1, 2, 0, 3)), pbTestUint(2, 1)))
	insert(5, agyTestRoot(agyTestChat("claude-opus-4-6", agyTestUsage(1_000_000, 0, 0, 1_000_000)), nil))
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture db: %v", err)
	}
	if err := os.Chtimes(dbPath, mtime, mtime); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	plainPath := filepath.Join(agyDir, "plain.db")
	plain := agyTestDB(t, plainPath, "CREATE TABLE other (x integer)")
	if err := plain.Close(); err != nil {
		t.Fatalf("close plain db: %v", err)
	}

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Agy: []AgyRoot{{Dir: agyDir, Lana: true}}})
	rows := store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 4 {
		t.Fatalf("calls = %d, want 4 (malformed row skipped): %+v", calls, rows)
	}

	stepHour := stepTime.UTC().Truncate(time.Hour).UnixMilli()
	mtimeHour := mtime.UTC().Truncate(time.Hour).UnixMilli()

	first, ok := findRow(rows, func(r Row) bool { return r.Model == "gemini-test" && r.Hour == stepHour })
	if !ok {
		t.Fatalf("no step-time gemini row: %+v", rows)
	}
	if first.Source != SourceAgy || first.Session != "conversation-1" || first.Project != "" || !first.LanaHome {
		t.Fatalf("identity = %+v", first)
	}
	if first.Calls != 1 || first.Input != 100 || first.CacheRead != 20 || first.Reasoning != 3 || first.Output != 7 {
		t.Fatalf("tokens = %+v", first)
	}
	if first.CostUSD != 0 || first.Unpriced != 130 || first.Fast {
		t.Fatalf("pricing = %+v", first)
	}

	unpacked, ok := findRow(rows, func(r Row) bool { return r.Model == "gemini-unpacked" })
	if !ok || unpacked.Hour != stepHour || unpacked.Unpriced != 6 {
		t.Fatalf("unpacked row = %+v, ok = %v", unpacked, ok)
	}

	fallback, ok := findRow(rows, func(r Row) bool { return r.Model == "gemini-test" && r.Hour == mtimeHour })
	if !ok {
		t.Fatalf("no mtime fallback row: %+v", rows)
	}
	if fallback.Input != 10 || fallback.Output != 5 || fallback.Unpriced != 15 {
		t.Fatalf("fallback row = %+v", fallback)
	}

	priced, ok := findRow(rows, func(r Row) bool { return r.Model == "claude-opus-4-6" })
	if !ok || priced.CostUSD != 30 || priced.Unpriced != 0 {
		t.Fatalf("priced agy row = %+v, ok = %v", priced, ok)
	}

	store.mu.Lock()
	plainState := store.files[plainPath]
	store.mu.Unlock()
	if plainState == nil || plainState.Kind != kindAgy || len(plainState.Rows) != 0 {
		t.Fatalf("plain db state = %+v", plainState)
	}
}

func TestAgySkipsMalformedRootAndUsage(t *testing.T) {
	dir := t.TempDir()
	agyDir := filepath.Join(dir, "antigravity")
	dbPath := filepath.Join(agyDir, "bad.db")
	db := agyTestDB(t, dbPath,
		"CREATE TABLE gen_metadata (idx integer primary key, data blob, size integer)",
		"CREATE TABLE steps (idx integer primary key, metadata blob)",
	)
	rows := [][]byte{
		{0x0a, 0xff}, // length past end
		append(pbTestBytes(1, []byte{0x3a, 0x02, 0x01}), []byte{0x08, 0x01}...), // bad chat field
		[]byte{0x00}, // field number 0
	}
	for i, data := range rows {
		if _, err := db.Exec("INSERT INTO gen_metadata(idx, data, size) VALUES(?, ?, ?)", i+1, data, len(data)); err != nil {
			t.Fatalf("insert: %v", err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	store := openTestStore(t, dir)
	scanTestRoots(t, store, Roots{Agy: []AgyRoot{{Dir: agyDir}}})
	if rows := store.rowsSnapshot(); len(rows) != 0 {
		t.Fatalf("rows = %+v, want none", rows)
	}
}

// TestAgySymlinkedAccountCountsOnce verifies that a named Antigravity account
// whose conversations directory symlinks to the built-in ~/.gemini directory
// is counted once, attributed to the real owner directory, and that any stale
// duplicate symlink entry already saved in the index is pruned on rescan.
func TestAgySymlinkedAccountCountsOnce(t *testing.T) {
	dir := t.TempDir()
	ownerDir := filepath.Join(dir, "gemini", "antigravity-cli", "conversations")
	stepTime := time.Now().Add(-3 * time.Hour).UTC().Truncate(time.Minute)
	dbPath := filepath.Join(ownerDir, "conv-1.db")

	db := agyTestDB(t, dbPath,
		"CREATE TABLE gen_metadata (idx integer primary key, data blob, size integer)",
		"CREATE TABLE steps (idx integer primary key, metadata blob)",
	)
	if _, err := db.Exec("INSERT INTO steps(idx, metadata) VALUES(1, ?)", agyTestStepMetadata(stepTime)); err != nil {
		t.Fatalf("insert step: %v", err)
	}
	if _, err := db.Exec("INSERT INTO gen_metadata(idx, data, size) VALUES(1, ?, 1)",
		agyTestRoot(agyTestChat("gemini-test", agyTestUsage(100, 50, 0, 10)), agyTestPackedSteps(1))); err != nil {
		t.Fatalf("insert gen_metadata: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close db: %v", err)
	}

	accountParent := filepath.Join(dir, "lana", "antigravity", "agy-2", ".gemini", "antigravity-cli")
	if err := os.MkdirAll(accountParent, 0o700); err != nil {
		t.Fatalf("mkdir account: %v", err)
	}
	linkedDir := filepath.Join(accountParent, "conversations")
	if err := os.Symlink(ownerDir, linkedDir); err != nil {
		t.Fatalf("symlink conversations: %v", err)
	}

	store := openTestStore(t, dir)
	// Seed a stale symlinked entry to simulate an index built before dedupe.
	linkedDB := filepath.Join(linkedDir, "conv-1.db")
	store.mu.Lock()
	store.files[linkedDB] = &fileState{
		Path: linkedDB,
		Kind: kindAgy,
		Lana: true,
		Rows: []Row{{
			Hour:      stepTime.UTC().Truncate(time.Hour).UnixMilli(),
			Source:    SourceAgy,
			Session:   "conv-1",
			Model:     "gemini-test",
			LanaHome:  true,
			Calls:     1,
			Input:     100,
			CacheRead: 50,
			Output:    10,
		}},
	}
	store.mu.Unlock()

	// Listed with the symlinked account first: the real owner directory must win
	// and the stale symlink entry must be removed.
	scanTestRoots(t, store, Roots{Agy: []AgyRoot{
		{Dir: linkedDir, Lana: true},
		{Dir: ownerDir, Lana: false},
	}})

	rows := store.rowsSnapshot()
	if calls := totalCalls(rows); calls != 1 {
		t.Fatalf("calls = %d, want 1 (symlink duplicate counted): %+v", calls, rows)
	}
	for _, row := range rows {
		if row.LanaHome {
			t.Fatalf("conversation attributed to symlinked account: %+v", row)
		}
	}
	store.mu.Lock()
	_, staleKept := store.files[linkedDB]
	store.mu.Unlock()
	if staleKept {
		t.Fatalf("stale symlink entry %s was not pruned from index", linkedDB)
	}
}
