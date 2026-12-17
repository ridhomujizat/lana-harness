package usage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	indexVersion   = 2
	retentionDays  = 400
	saveEveryFiles = 500
)

// Kinds of indexed history files.
const (
	kindClaude = "claude"
	kindOMP    = "omp"
	kindAgy    = "agy"
	kindCmd    = "cmd"
	kindDsh    = "dsh"
	kindCodex  = "codex"
)

// readResult is what one file read contributes to the index.
type readResult struct {
	rows      []Row
	offset    int64
	recentIDs []string
	session   string
	project   string
	model     string
}

// fileState is the index entry of one history file.
type fileState struct {
	Path      string   `json:"path"`
	Kind      string   `json:"kind"`
	Lana      bool     `json:"lana,omitempty"`
	Size      int64    `json:"size"`
	MTimeNS   int64    `json:"mtime_ns"`
	Offset    int64    `json:"offset,omitempty"`
	Session   string   `json:"session,omitempty"`
	Project   string   `json:"project,omitempty"`
	Model     string   `json:"model,omitempty"`
	RecentIDs []string `json:"recent_ids,omitempty"`
	Rows      []Row    `json:"rows,omitempty"`
}

// indexFile is the JSON document of <lana home>/usage/index.json.
type indexFile struct {
	Version int          `json:"version"`
	Files   []*fileState `json:"files"`
	Router  []Row        `json:"router"`
	// RouterCursor is the highest router call id folded into Router so far.
	// An index written before the cursor existed loads as 0 (REQ-USG-004).
	RouterCursor int64 `json:"router_cursor,omitempty"`
}

// Store is the folded usage index. It is safe for concurrent use: Dashboard
// and Progress never wait for a whole scan.
type Store struct {
	mu           sync.Mutex
	path         string
	files        map[string]*fileState
	router       []Row
	routerCursor int64
	scanning     bool
	progress     Progress
}

// Open loads the index at path. A missing file is an empty store. A corrupt
// file is also an empty store, with a warning and no error.
func Open(path string) (*Store, error) {
	store := &Store{path: path, files: map[string]*fileState{}}
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("usage: read index", "path", path, "err", err)
		}
		return store, nil
	}
	var doc indexFile
	if err := json.Unmarshal(data, &doc); err != nil {
		slog.Warn("usage: index is corrupt, starting empty", "path", path)
		return store, nil
	}
	if doc.Version != indexVersion && doc.Version != 1 {
		slog.Warn("usage: index is corrupt, starting empty", "path", path)
		return store, nil
	}
	for _, state := range doc.Files {
		if state == nil || state.Path == "" {
			continue
		}
		if state.Rows == nil {
			state.Rows = []Row{}
		}
		store.files[state.Path] = state
	}
	// REQ-USG-016: a version-1 index keeps its history-file rows but drops
	// its router rows and cursor, so the router records fold again under
	// REQ-USG-014/015. The next save writes version 2.
	if doc.Version == 1 {
		slog.Info("usage: upgrading index from version 1, the router records fold again", "path", path)
		return store, nil
	}
	if doc.Router != nil {
		store.router = doc.Router
	}
	store.routerCursor = doc.RouterCursor
	return store, nil
}

// Progress returns a copy of the scan progress.
func (s *Store) Progress() Progress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.progress
}

// SetRouterRows replaces the stored Lana rows at or after since with rows.
// Rows the router no longer keeps (older than since) stay in the index.
func (s *Store) SetRouterRows(rows []Row, since int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept := make([]Row, 0, len(s.router)+len(rows))
	for _, row := range s.router {
		if row.Hour < since {
			kept = append(kept, row)
		}
	}
	for _, row := range rows {
		if row.Source == "" {
			row.Source = SourceLana
		}
		kept = append(kept, row)
	}
	s.router = kept
	if err := s.saveLocked(); err != nil {
		slog.Warn("usage: save index", "path", s.path, "err", err)
	}
}

// AddRouterRows merges rows into the stored Lana rows by the aggregation key
// and records cursor as the highest router call id folded so far. The cursor
// only moves forward, so a lower cursor is ignored (REQ-USG-004).
func (s *Store) AddRouterRows(rows []Row, cursor int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range rows {
		if rows[i].Source == "" {
			rows[i].Source = SourceLana
		}
	}
	s.router = aggregateRows(s.router, rows)
	if cursor > s.routerCursor {
		s.routerCursor = cursor
	}
	if err := s.saveLocked(); err != nil {
		slog.Warn("usage: save index", "path", s.path, "err", err)
	}
}

// RouterCursor returns the highest router call id folded into the index, 0
// when none was folded yet.
func (s *Store) RouterCursor() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.routerCursor
}

// scanTask is one file a scan reads.
type scanTask struct {
	path string
	kind string
	lana bool
}

// Scan folds new usage from roots into the index. Only one scan runs at a
// time: a second concurrent call returns nil immediately.
func (s *Store) Scan(ctx context.Context, roots Roots) error {
	s.mu.Lock()
	if s.scanning {
		s.mu.Unlock()
		return nil
	}
	s.scanning = true
	s.progress.Running = true
	s.progress.FilesDone = 0
	s.progress.FilesTotal = 0
	s.mu.Unlock()

	tasks := discover(roots)

	s.mu.Lock()
	s.progress.FilesTotal = len(tasks)
	s.mu.Unlock()

	if err := ctx.Err(); err != nil {
		s.finishScan()
		return err
	}

	s.pruneDuplicateAliases(tasks)

	for i, task := range tasks {
		if err := ctx.Err(); err != nil {
			s.finishScan()
			return err
		}
		if err := s.scanFile(ctx, task); err != nil {
			slog.Warn("usage: scan file", "path", task.path, "err", err)
		}
		s.mu.Lock()
		s.progress.FilesDone = i + 1
		if (i+1)%saveEveryFiles == 0 {
			if err := s.saveLocked(); err != nil {
				slog.Warn("usage: save index", "path", s.path, "err", err)
			}
		}
		s.mu.Unlock()
	}

	s.mu.Lock()
	s.progress.Running = false
	s.progress.FinishedAt = time.Now().UnixMilli()
	s.scanning = false
	err := s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		slog.Warn("usage: save index", "path", s.path, "err", err)
	}
	return nil
}

// pruneDuplicateAliases removes previously indexed Antigravity or Codex entries
// whose path is a symlink alias of a discovered task (for example an existing
// index created before Antigravity symlink deduplication).
func (s *Store) pruneDuplicateAliases(tasks []scanTask) {
	discovered := make(map[string]struct{}, len(tasks))
	realPaths := make(map[string]struct{})
	for _, task := range tasks {
		if task.kind != kindAgy && task.kind != kindCodex {
			continue
		}
		discovered[task.path] = struct{}{}
		if real, err := filepath.EvalSymlinks(task.path); err == nil {
			realPaths[real] = struct{}{}
		}
	}
	if len(realPaths) == 0 {
		return
	}
	s.mu.Lock()
	var candidates []string
	for path, state := range s.files {
		if state.Kind != kindAgy && state.Kind != kindCodex {
			continue
		}
		if _, ok := discovered[path]; ok {
			continue
		}
		candidates = append(candidates, path)
	}
	s.mu.Unlock()
	if len(candidates) == 0 {
		return
	}
	var stale []string
	for _, path := range candidates {
		if real, err := filepath.EvalSymlinks(path); err == nil {
			if _, dup := realPaths[real]; dup {
				stale = append(stale, path)
			}
		}
	}
	if len(stale) == 0 {
		return
	}
	s.mu.Lock()
	for _, path := range stale {
		delete(s.files, path)
	}
	s.mu.Unlock()
}

// finishScan clears the scan guard after a cancelled scan and saves what was
// read so far.
func (s *Store) finishScan() {
	s.mu.Lock()
	s.progress.Running = false
	s.scanning = false
	err := s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		slog.Warn("usage: save index", "path", s.path, "err", err)
	}
}

// scanFile reads one file outside the lock and merges its rows under it.
func (s *Store) scanFile(ctx context.Context, task scanTask) error {
	info, err := os.Stat(task.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("usage: stat %s: %w", task.path, err)
	}

	s.mu.Lock()
	previous := s.files[task.path]
	var state fileState
	if previous != nil {
		state = *previous
	}
	s.mu.Unlock()

	switch task.kind {
	case kindAgy:
		return s.scanAgyFile(ctx, task, info, state)
	case kindDsh:
		return s.scanDshFile(ctx, task, info, state)
	default:
		return s.scanJSONLFile(task, info, state)
	}
}

// scanDshFile re-reads a compressed session file fully whenever its size or
// mtime changed, replacing its rows. A corrupt or over-limit file is skipped
// with a warning and keeps its previous rows.
func (s *Store) scanDshFile(ctx context.Context, task scanTask, info os.FileInfo, state fileState) error {
	if state.Kind == kindDsh && state.Size == info.Size() && state.MTimeNS == info.ModTime().UnixNano() {
		return nil
	}
	rows, err := readDsh(task.path)
	if err != nil {
		slog.Warn("usage: skip dsh file", "path", task.path, "err", err)
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.files[task.path]
	if next == nil {
		next = &fileState{Path: task.path}
		s.files[task.path] = next
	}
	next.Kind = kindDsh
	next.Size = info.Size()
	next.MTimeNS = info.ModTime().UnixNano()
	next.Offset = 0
	next.Rows = aggregateRows(nil, rows)
	return nil
}

// scanAgyFile re-reads a database fully whenever its size or mtime changed.
func (s *Store) scanAgyFile(ctx context.Context, task scanTask, info os.FileInfo, state fileState) error {
	if state.Kind == kindAgy && state.Size == info.Size() && state.MTimeNS == info.ModTime().UnixNano() {
		return nil
	}
	rows, err := readAgy(ctx, task.path, task.lana, info.ModTime())
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.files[task.path]
	if next == nil {
		next = &fileState{Path: task.path}
		s.files[task.path] = next
	}
	next.Kind = kindAgy
	next.Lana = task.lana
	next.Size = info.Size()
	next.MTimeNS = info.ModTime().UnixNano()
	next.Offset = 0
	next.Rows = aggregateRows(nil, rows)
	return nil
}

// scanJSONLFile reads only the growth of a Claude Code or OMP file, and reads
// it again from the start when it shrank or changed size without growing.
func (s *Store) scanJSONLFile(task scanTask, info os.FileInfo, state fileState) error {
	mode := jsonlMode(state, info)
	if mode == jsonlSkip {
		return nil
	}
	start := int64(0)
	recent := []string(nil)
	session, project, model := "", "", ""
	if mode == jsonlIncremental {
		start = state.Offset
		recent = state.RecentIDs
		session = state.Session
		project = state.Project
		model = state.Model
	}

	var res readResult
	var err error
	switch task.kind {
	case kindClaude:
		res, err = readClaude(task.path, start, recent)
	case kindOMP:
		res, err = readOMP(task.path, start, session, project)
	case kindCmd:
		res, err = readCmd(task.path, start, recent, session, project)
	case kindCodex:
		res, err = readCodex(task.path, start, session, project, model)
	default:
		return fmt.Errorf("usage: unknown file kind %q for %s", task.kind, task.path)
	}
	if err != nil {
		return err
	}
	if task.kind == kindCodex {
		for i := range res.rows {
			res.rows[i].LanaHome = task.lana
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.files[task.path]
	if next == nil {
		next = &fileState{Path: task.path}
		s.files[task.path] = next
	}
	next.Kind = task.kind
	next.Lana = task.lana
	next.Size = info.Size()
	next.MTimeNS = info.ModTime().UnixNano()
	next.Offset = res.offset
	if mode == jsonlIncremental {
		next.Rows = aggregateRows(next.Rows, res.rows)
	} else {
		next.Rows = aggregateRows(nil, res.rows)
	}
	if task.kind == kindClaude || task.kind == kindCmd {
		next.RecentIDs = res.recentIDs
	}
	if task.kind == kindOMP || task.kind == kindCmd || task.kind == kindCodex {
		if res.session != "" {
			next.Session = res.session
		}
		if res.project != "" {
			next.Project = res.project
		}
	}
	if task.kind == kindCodex && res.model != "" {
		next.Model = res.model
	}
	return nil
}

// JSONL read modes.
const (
	jsonlSkip = iota
	jsonlIncremental
	jsonlFull
)

// jsonlMode decides how to read a JSONL file from its state and its stat.
func jsonlMode(state fileState, info os.FileInfo) int {
	if state.Kind == "" {
		return jsonlFull
	}
	if state.Size == info.Size() && state.MTimeNS == info.ModTime().UnixNano() {
		return jsonlSkip
	}
	if info.Size() > state.Size {
		return jsonlIncremental
	}
	return jsonlFull
}

// rowKey is the aggregation key of a Row: one hour, session, project, model
// and speed, plus source, Lana home and whether the cost was priced from the
// table.
type rowKey struct {
	hour    int64
	source  string
	session string
	project string
	model   string
	fast    bool
	lana    bool
	priced  bool
}

// aggregateRows merges add into existing by rowKey and returns a sorted
// slice. existing is not modified.
func aggregateRows(existing, add []Row) []Row {
	if len(existing) == 0 && len(add) == 0 {
		return []Row{}
	}
	merged := make(map[rowKey]*Row, len(existing)+len(add))
	merge := func(row Row) {
		key := rowKey{
			hour: row.Hour, source: row.Source, session: row.Session,
			project: row.Project, model: row.Model, fast: row.Fast, lana: row.LanaHome,
			priced: row.Priced,
		}
		if current, ok := merged[key]; ok {
			current.Calls += row.Calls
			current.Input += row.Input
			current.CacheRead += row.CacheRead
			current.CacheWrite5m += row.CacheWrite5m
			current.CacheWrite1h += row.CacheWrite1h
			current.Output += row.Output
			current.Reasoning += row.Reasoning
			current.CostUSD += row.CostUSD
			current.Unpriced += row.Unpriced
			return
		}
		copied := row
		merged[key] = &copied
	}
	for _, row := range existing {
		merge(row)
	}
	for _, row := range add {
		merge(row)
	}
	out := make([]Row, 0, len(merged))
	for _, row := range merged {
		out = append(out, *row)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Hour != b.Hour {
			return a.Hour < b.Hour
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.Session != b.Session {
			return a.Session < b.Session
		}
		if a.Project != b.Project {
			return a.Project < b.Project
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		if a.Fast != b.Fast {
			return !a.Fast
		}
		if a.LanaHome != b.LanaHome {
			return !a.LanaHome
		}
		return !a.Priced
	})
	return out
}

// rowsSnapshot copies every stored row, file rows and router rows.
func (s *Store) rowsSnapshot() []Row {
	s.mu.Lock()
	defer s.mu.Unlock()
	count := len(s.router)
	for _, state := range s.files {
		count += len(state.Rows)
	}
	out := make([]Row, 0, count)
	for _, state := range s.files {
		out = append(out, state.Rows...)
	}
	out = append(out, s.router...)
	return out
}

// saveLocked writes the index atomically. The caller holds s.mu.
func (s *Store) saveLocked() error {
	cutoff := time.Now().Add(-retentionDays * 24 * time.Hour).UnixMilli()
	files := make([]*fileState, 0, len(s.files))
	for _, state := range s.files {
		state.Rows = pruneRows(state.Rows, cutoff)
		files = append(files, state)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	s.router = pruneRows(s.router, cutoff)
	doc := indexFile{Version: indexVersion, Files: files, Router: s.router, RouterCursor: s.routerCursor}
	data, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("usage: marshal index: %w", err)
	}
	if err := writeFileAtomic(s.path, data); err != nil {
		return fmt.Errorf("usage: write index %s: %w", s.path, err)
	}
	return nil
}

// pruneRows drops rows older than cutoff.
func pruneRows(rows []Row, cutoff int64) []Row {
	out := make([]Row, 0, len(rows))
	for _, row := range rows {
		if row.Hour >= cutoff {
			out = append(out, row)
		}
	}
	return out
}

// writeFileAtomic writes data to a temp file in the same directory and
// renames it over path. The file is 0600 and the parent is 0700.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".index-*.json")
	if err != nil {
		return err
	}
	temp := file.Name()
	defer func() {
		if temp != "" {
			_ = os.Remove(temp)
		}
	}()
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(temp, path); err != nil {
		return err
	}
	temp = ""
	return nil
}

// discover collects the files of every root. A missing root is skipped
// silently.
func discover(roots Roots) []scanTask {
	var tasks []scanTask
	for _, root := range roots.Claude {
		discoverClaude(root, &tasks)
	}
	for _, root := range roots.OMP {
		discoverOMP(root, &tasks)
	}
	seenAgy := map[string]*seenFile{}
	for _, root := range roots.Agy {
		discoverAgy(root, seenAgy, &tasks)
	}
	for _, root := range roots.Cmd {
		discoverCmd(root, &tasks)
	}
	for _, root := range roots.Dsh {
		discoverDsh(root, &tasks)
	}
	seenCodex := map[string]*seenFile{}
	for _, root := range roots.Codex {
		discoverCodex(root, seenCodex, &tasks)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].path < tasks[j].path })
	return tasks
}

// discoverClaude walks <root>/<project>/*.jsonl and
// <root>/<project>/<session>/subagents/*.jsonl.
func discoverClaude(root string, tasks *[]scanTask) {
	projects, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		projectDir := filepath.Join(root, project.Name())
		entries, err := os.ReadDir(projectDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			path := filepath.Join(projectDir, entry.Name())
			if entry.IsDir() {
				appendJSONL(filepath.Join(path, "subagents"), kindClaude, false, tasks)
				continue
			}
			if strings.HasSuffix(entry.Name(), ".jsonl") {
				*tasks = append(*tasks, scanTask{path: path, kind: kindClaude})
			}
		}
	}
}

// discoverOMP walks <root>/*/*.jsonl.
func discoverOMP(root string, tasks *[]scanTask) {
	sessions, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, session := range sessions {
		if !session.IsDir() {
			continue
		}
		appendJSONL(filepath.Join(root, session.Name()), kindOMP, false, tasks)
	}
}

// discoverAgy collects every *.db directly in an Antigravity directory. A named
// Lana Antigravity account may symlink its conversations directory to the
// built-in ~/.gemini one, so seen dedupes the same database by its resolved
// real path and prefers the real owner directory.
func discoverAgy(root AgyRoot, seen map[string]*seenFile, tasks *[]scanTask) {
	info, err := os.Lstat(root.Dir)
	if err != nil {
		return
	}
	owner := info.Mode()&os.ModeSymlink == 0
	entries, err := os.ReadDir(root.Dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".db") {
			continue
		}
		addDedupTask(filepath.Join(root.Dir, entry.Name()), kindAgy, root.Lana, owner, seen, tasks)
	}
}

// discoverCmd walks <root>/<project>/<uuid>.jsonl. A file whose name has a
// second dot before .jsonl is a sidecar (*.checkpoints.jsonl and the like) and
// is skipped.
func discoverCmd(root string, tasks *[]scanTask) {
	projects, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, project := range projects {
		if !project.IsDir() {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(root, project.Name()))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.HasSuffix(name, ".jsonl") {
				continue
			}
			if strings.Contains(strings.TrimSuffix(name, ".jsonl"), ".") {
				continue
			}
			*tasks = append(*tasks, scanTask{
				path: filepath.Join(root, project.Name(), name),
				kind: kindCmd,
			})
		}
	}
}

// discoverDsh walks <root>/*/session-*/session.v4.jsonl.zstd.
func discoverDsh(root string, tasks *[]scanTask) {
	buckets, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, bucket := range buckets {
		if !bucket.IsDir() {
			continue
		}
		bucketDir := filepath.Join(root, bucket.Name())
		sessions, err := os.ReadDir(bucketDir)
		if err != nil {
			continue
		}
		for _, session := range sessions {
			if !session.IsDir() || !strings.HasPrefix(session.Name(), "session-") {
				continue
			}
			path := filepath.Join(bucketDir, session.Name(), "session.v4.jsonl.zstd")
			if info, err := os.Stat(path); err != nil || info.IsDir() {
				continue
			}
			*tasks = append(*tasks, scanTask{path: path, kind: kindDsh})
		}
	}
}

// appendJSONL adds every *.jsonl file of dir to tasks.
func appendJSONL(dir, kind string, lana bool, tasks *[]scanTask) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		*tasks = append(*tasks, scanTask{path: filepath.Join(dir, entry.Name()), kind: kind, lana: lana})
	}
}

// seenFile is a history file already discovered by its resolved real path.
// owner marks a task found through a real directory (the built-in account); a
// named account links its directory to the owner's.
type seenFile struct {
	index int
	owner bool
}

// discoverCodex walks <root>/sessions/YYYY/MM/DD/rollout-*.jsonl. The sessions
// directory may be a symlink (a named account shares the owner's history), so
// the walk follows it and seen dedupes the same rollout by its resolved real
// path (REQ-WCX-006).
func discoverCodex(root CodexRoot, seen map[string]*seenFile, tasks *[]scanTask) {
	sessions := filepath.Join(root.Dir, "sessions")
	info, err := os.Lstat(sessions)
	if err != nil {
		return
	}
	owner := info.Mode()&os.ModeSymlink == 0
	years, err := os.ReadDir(sessions)
	if err != nil {
		return
	}
	for _, year := range years {
		if !year.IsDir() {
			continue
		}
		yearDir := filepath.Join(sessions, year.Name())
		months, err := os.ReadDir(yearDir)
		if err != nil {
			continue
		}
		for _, month := range months {
			if !month.IsDir() {
				continue
			}
			monthDir := filepath.Join(yearDir, month.Name())
			days, err := os.ReadDir(monthDir)
			if err != nil {
				continue
			}
			for _, day := range days {
				if !day.IsDir() {
					continue
				}
				dayDir := filepath.Join(monthDir, day.Name())
				entries, err := os.ReadDir(dayDir)
				if err != nil {
					continue
				}
				for _, entry := range entries {
					name := entry.Name()
					if entry.IsDir() || !strings.HasPrefix(name, "rollout-") || !strings.HasSuffix(name, ".jsonl") {
						continue
					}
					addDedupTask(filepath.Join(dayDir, name), kindCodex, root.Lana, owner, seen, tasks)
				}
			}
		}
	}
}

// addDedupTask adds a file once by its resolved real path. A file already seen
// through a symlinked account root is re-attributed to the owner root, so the
// built-in account owns the conversation.
func addDedupTask(path, kind string, lana, owner bool, seen map[string]*seenFile, tasks *[]scanTask) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		real = path
	}
	if previous, ok := seen[real]; ok {
		if owner && !previous.owner {
			(*tasks)[previous.index].path = path
			(*tasks)[previous.index].lana = lana
			previous.owner = true
		}
		return
	}
	*tasks = append(*tasks, scanTask{path: path, kind: kind, lana: lana})
	seen[real] = &seenFile{index: len(*tasks) - 1, owner: owner}
}
