package workbench

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/claudeshare"
	"github.com/ridhomujizat/lana-harness/internal/sqlitex"
)

// Spec 88: Codex in the Workbench. Codex hooks need a trust hash the owner has
// to review, so a hook lana installs would not run; the core learns a pane's
// conversation from the files its codex process has open instead (REQ-WCX-003).

// AgentCodex is the agent label of Codex panes.
const AgentCodex = "codex"

// codexLockDir is the folder a running codex keeps its thread-writer locks in,
// under its CODEX_HOME.
const codexLockDir = "thread-writer-locks"

// isCodexID reports whether id can be a Codex thread id: a canonical UUID,
// 8-4-4-4-12 hex digits, lower or upper case (spec 88 REQ-WCX-003).
func isCodexID(id string) bool { return claudeIDPattern.MatchString(id) }

// codexFromOpenFiles returns the conversation a codex process has open from the
// paths of its open files (spec 88 REQ-WCX-003). The first path of the shape
// <dir>/thread-writer-locks/<uuid>.lock names the thread id and the account
// folder <dir>. home is "" when <dir> is the owner's CODEX_HOME, else <dir> is
// the named account whose home it is.
func codexFromOpenFiles(paths []string, ownerHome string) (id, home string, ok bool) {
	for _, path := range paths {
		dir, thread, found := codexThreadLock(path)
		if !found {
			continue
		}
		if sameDir(dir, ownerHome) {
			return thread, "", true
		}
		return thread, dir, true
	}
	return "", "", false
}

// codexThreadLock splits a <dir>/thread-writer-locks/<uuid>.lock path into the
// account folder and the thread id. Any other path gives false.
func codexThreadLock(path string) (dir, id string, ok bool) {
	path = filepath.Clean(path)
	thread, found := strings.CutSuffix(filepath.Base(path), ".lock")
	if !found || !isCodexID(thread) {
		return "", "", false
	}
	locks := filepath.Dir(path)
	if filepath.Base(locks) != codexLockDir {
		return "", "", false
	}
	dir = filepath.Dir(locks)
	if dir == "." {
		return "", "", false
	}
	return dir, thread, true
}

// codexLookup finds a Codex pane's conversation from the pane's foreground
// codex process (spec 88 REQ-WCX-003). In-process Codex versions (<=0.172) hold
// <CODEX_HOME>/thread-writer-locks/<uuid>.lock directly; daemon-mode Codex
// versions (>=0.177) run the TUI as a thin client talking to a shared
// app-server daemon, so the fallback resolves CODEX_HOME from the TUI's open
// SQLite files/environment and correlates the TUI's PID in logs_*.sqlite,
// resume argv, and state_*.sqlite. The account folder goes into ConfigDir, ""
// for the owner's CODEX_HOME. What it finds is recorded for the pane like the
// agy record (REQ-WAG-001).
func codexLookup(q agentQuery) (agentFound, bool) {
	if q.PID <= 0 {
		return agentFound{}, false
	}
	owner := claudeshare.CodexOwnerHome()
	files := openFiles(q.PID)
	id, home, ok := codexFromOpenFiles(files, owner)
	if !ok {
		codexHome, configDir := codexHomeForQuery(q, files, owner)
		if codexHome == "" {
			return agentFound{}, false
		}
		id = codexLookupDaemon(codexHome, q.PID, q.Cwd, processArgv(q.PID), processStartTime(q.PID), q.Started)
		if id == "" {
			return agentFound{}, false
		}
		home = configDir
	}
	found := agentFound{ID: id, ConfigDir: home}
	recordCodexFound(q.LanaHome, q.SessionID, found)
	return found, true
}

// codexHomeForQuery determines the CODEX_HOME directory for a daemon-mode Codex
// TUI process, plus the account ConfigDir ("" when it is ownerHome). Open
// SQLite files take precedence because REQ-WCX-002 never symlinks SQLite
// databases across named accounts; ProcEnv and session Env follow before
// falling back to ownerHome.
func codexHomeForQuery(q agentQuery, files []string, ownerHome string) (codexHome, configDir string) {
	codexHome = codexHomeFromOpenFiles(files)
	if codexHome == "" {
		codexHome = envValueLast(q.ProcEnv, "CODEX_HOME")
	}
	if codexHome == "" {
		codexHome = envValueLast(q.Env, "CODEX_HOME")
	}
	if codexHome == "" {
		codexHome = ownerHome
	}
	if codexHome == "" {
		return "", ""
	}
	codexHome = filepath.Clean(codexHome)
	if sameDir(codexHome, ownerHome) {
		return codexHome, ""
	}
	return codexHome, codexHome
}

// codexHomeFromOpenFiles returns the CODEX_HOME folder of a Codex TUI process
// from any open Codex SQLite database (<dir>/{state,logs,goals,memories,queue}_<N>.sqlite).
func codexHomeFromOpenFiles(paths []string) string {
	for _, path := range paths {
		if dir, ok := codexSQLiteHome(path); ok {
			return dir
		}
	}
	return ""
}

// codexSQLiteHome extracts the parent directory from a Codex SQLite path
// (including -wal / -shm sidecars). Any other path gives false.
func codexSQLiteHome(path string) (string, bool) {
	clean := filepath.Clean(path)
	base := filepath.Base(clean)
	base = strings.TrimSuffix(base, "-wal")
	base = strings.TrimSuffix(base, "-shm")
	stem, ok := strings.CutSuffix(base, ".sqlite")
	if !ok {
		return "", false
	}
	i := strings.LastIndexByte(stem, '_')
	if i <= 0 || !isDigits(stem[i+1:]) {
		return "", false
	}
	switch stem[:i] {
	case "state", "logs", "goals", "memories", "queue":
	default:
		return "", false
	}
	dir := filepath.Dir(clean)
	if dir == "." || dir == string(filepath.Separator) {
		return "", false
	}
	return dir, true
}

// codexLookupDaemon resolves a daemon-mode Codex TUI's active thread id using
// three layered signals: an explicit `codex resume <uuid>` argument (yielded
// only to a post-startup /new or /resume handshake in logs_*.sqlite),
// logs_*.sqlite PID handshake correlation (preferring two-hop correlation via
// app_server.connection_id), and state_*.sqlite thread timing/recency.
func codexLookupDaemon(codexHome string, pid int, cwd string, argv []string, procStart, started time.Time) string {
	var minLogTime time.Time
	switch {
	case !procStart.IsZero():
		minLogTime = procStart.Add(-2 * time.Second)
	case !started.IsZero():
		minLogTime = started.Add(-5 * time.Second)
	}

	// An explicit `codex resume <uuid>` argument is authoritative at startup,
	// avoiding cross-pane races when several panes restore at once. Still check
	// logs_*.sqlite for a post-startup /new or /resume switch (>5s after start).
	if argID := codexResumeArgID(argv); argID != "" {
		baseStart := procStart
		if baseStart.IsZero() {
			baseStart = started
		}
		if !baseStart.IsZero() {
			if switchedID, _ := codexThreadFromLogs(codexHome, pid, baseStart.Add(5*time.Second), cwd); switchedID != "" {
				return switchedID
			}
		}
		return argID
	}

	id, tuiTime := codexThreadFromLogs(codexHome, pid, minLogTime, cwd)
	if id != "" {
		return id
	}
	refTime := tuiTime
	if refTime.IsZero() {
		refTime = procStart
	}
	if refTime.IsZero() {
		refTime = started
	}
	return codexThreadFromState(codexHome, cwd, refTime, codexHasResumeLastArg(argv))
}

// codexLatestSQLite returns the highest-numbered <prefix><N>.sqlite file in
// dir (for example logs_2.sqlite or state_5.sqlite), or "" when none exists.
func codexLatestSQLite(dir, prefix string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	bestVer := -1
	bestName := ""
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		rest, ok := strings.CutPrefix(name, prefix)
		if !ok {
			continue
		}
		verStr, ok := strings.CutSuffix(rest, ".sqlite")
		if !ok || !isDigits(verStr) {
			continue
		}
		ver, err := strconv.Atoi(verStr)
		if err != nil {
			continue
		}
		if ver > bestVer || (ver == bestVer && name > bestName) {
			bestVer = ver
			bestName = name
		}
	}
	if bestName == "" {
		return ""
	}
	return filepath.Join(dir, bestName)
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// codexOpenReadOnlySQLite opens a live WAL-mode Codex SQLite database read-only
// without setting immutable=1 so uncommitted WAL rows remain visible. Callers
// must close the handle promptly so WAL checkpoints are never held back.
func codexOpenReadOnlySQLite(path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	dsn := (&url.URL{
		Scheme:   "file",
		Path:     abs,
		RawQuery: "mode=ro&_pragma=busy_timeout(1000)&_pragma=query_only(1)",
	}).String()
	db, err := sqlitex.Open(dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// codexThreadFromLogs correlates pid against Codex's logs_*.sqlite database.
// In daemon mode, the TUI logs under process_uuid="pid:<pid>:<uuid>" with
// thread_id NULL when its rmcp server completes client initialization (or TUI
// startup), and the shared app-server daemon logs the corresponding thread_id
// under a thread/{start,resume,fork} RPC within ~15-100ms. Also returns the
// TUI anchor timestamp when present so state_*.sqlite can use it as a fallback.
func codexThreadFromLogs(codexHome string, pid int, minTime time.Time, cwd string) (string, time.Time) {
	if pid <= 0 {
		return "", time.Time{}
	}
	logsPath := codexLatestSQLite(codexHome, "logs_")
	if logsPath == "" {
		return "", time.Time{}
	}
	db, err := codexOpenReadOnlySQLite(logsPath)
	if err != nil {
		return "", time.Time{}
	}
	defer func() { _ = db.Close() }()

	// ';' is ':' + 1 in ASCII, so [pidLo, pidHi) is an exact prefix range that
	// uses idx_logs_process_uuid_threadless_ts.
	pidLo := fmt.Sprintf("pid:%d:", pid)
	pidHi := fmt.Sprintf("pid:%d;", pid)
	var minTS int64
	if !minTime.IsZero() && minTime.Unix() > 0 {
		minTS = minTime.Unix()
	}

	// 1. Direct PID match (e.g. in-process Codex without an open lock file).
	if id, ts, ok := codexDirectLogThread(db, pidLo, pidHi, minTS); ok {
		return id, ts
	}

	// 2. Daemon-mode handshake correlation: locate the TUI's latest rmcp
	// client-initialized handshake. When absent (for instance, a TUI that
	// attached to an already-loaded thread), return only the startup timestamp
	// as a hint for state_*.sqlite so we never match a sibling pane's thread.
	tuiTime, ok := codexLatestRMCPInit(db, pidLo, pidHi, minTS)
	if !ok {
		return "", codexLatestStartupTime(db, pidLo, pidHi, minTS)
	}

	// 2a. Two-hop correlation via app_server.connection_id: the daemon logs
	// rmcp::service (server_name=codex_tui, Service initialized as client)
	// within microseconds of the TUI's rmcp::handler::server init, carrying the
	// connection id that also tags the thread's shell_snapshot row.
	if connID := codexConnectionIDForRMCP(db, tuiTime); connID != "" {
		if id := codexThreadForConnection(db, connID, tuiTime); id != "" {
			return id, tuiTime
		}
	}

	// 2b. Single-hop fallback when the daemon did not log rmcp::service.
	tuiSec := tuiTime.Unix()
	rows, err := db.Query(
		`SELECT ts, ts_nanos, thread_id, feedback_log_body
		 FROM logs
		 WHERE ts BETWEEN ? AND ?
		   AND thread_id IS NOT NULL
		   AND feedback_log_body LIKE '%rpc.method="thread/%'
		 ORDER BY ts ASC, ts_nanos ASC, id ASC
		 LIMIT 50`,
		tuiSec-2, tuiSec+5,
	)
	if err != nil {
		return "", tuiTime
	}
	defer func() { _ = rows.Close() }()

	type candidate struct {
		id       string
		delta    time.Duration
		absDelta time.Duration
	}
	var cands []candidate
	for rows.Next() {
		var (
			ts    int64
			nanos int64
			tid   sql.NullString
			body  sql.NullString
		)
		if err := rows.Scan(&ts, &nanos, &tid, &body); err != nil {
			continue
		}
		if !tid.Valid || !isCodexID(tid.String) || !isCodexThreadLifecycleRPC(body.String) {
			continue
		}
		delta := time.Unix(ts, nanos).Sub(tuiTime)
		if delta < -time.Second || delta > 3*time.Second {
			continue
		}
		abs := delta
		if abs < 0 {
			abs = -abs
		}
		cands = append(cands, candidate{id: tid.String, delta: delta, absDelta: abs})
	}
	if err := rows.Err(); err != nil || len(cands) == 0 {
		return "", tuiTime
	}

	// Lazily open state_*.sqlite only if we have a cwd to guard against
	// cross-directory misattribution when two panes start simultaneously.
	var stateDB *sql.DB
	if cwd != "" {
		if statePath := codexLatestSQLite(codexHome, "state_"); statePath != "" {
			if sdb, err := codexOpenReadOnlySQLite(statePath); err == nil {
				stateDB = sdb
				defer func() { _ = stateDB.Close() }()
			}
		}
	}

	bestIdx := -1
	for i, c := range cands {
		if stateDB != nil && !codexThreadCwdAllows(stateDB, c.id, cwd) {
			continue
		}
		if bestIdx < 0 {
			bestIdx = i
			continue
		}
		best := cands[bestIdx]
		if c.absDelta < best.absDelta ||
			(c.absDelta == best.absDelta && c.delta >= -200*time.Millisecond && best.delta < -200*time.Millisecond) {
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return "", tuiTime
	}
	return cands[bestIdx].id, tuiTime
}

func codexDirectLogThread(db *sql.DB, pidLo, pidHi string, minTS int64) (string, time.Time, bool) {
	rows, err := db.Query(
		`SELECT ts, ts_nanos, thread_id, feedback_log_body
		 FROM logs
		 WHERE process_uuid >= ? AND process_uuid < ?
		   AND ts >= ?
		   AND thread_id IS NOT NULL
		   AND feedback_log_body LIKE '%rpc.method="thread/%'
		 ORDER BY ts DESC, ts_nanos DESC, id DESC
		 LIMIT 10`,
		pidLo, pidHi, minTS,
	)
	if err != nil {
		return "", time.Time{}, false
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			ts    int64
			nanos int64
			tid   sql.NullString
			body  sql.NullString
		)
		if err := rows.Scan(&ts, &nanos, &tid, &body); err != nil {
			continue
		}
		if tid.Valid && isCodexID(tid.String) && isCodexThreadLifecycleRPC(body.String) {
			return tid.String, time.Unix(ts, nanos), true
		}
	}
	return "", time.Time{}, false
}

func codexLatestRMCPInit(db *sql.DB, pidLo, pidHi string, minTS int64) (time.Time, bool) {
	var ts, nanos int64
	err := db.QueryRow(
		`SELECT ts, ts_nanos
		 FROM logs
		 WHERE process_uuid >= ? AND process_uuid < ?
		   AND thread_id IS NULL
		   AND ts >= ?
		   AND target = 'rmcp::handler::server'
		   AND feedback_log_body LIKE '%client initialized%'
		 ORDER BY ts DESC, ts_nanos DESC, id DESC
		 LIMIT 1`,
		pidLo, pidHi, minTS,
	).Scan(&ts, &nanos)
	if err != nil || ts <= 0 {
		return time.Time{}, false
	}
	return time.Unix(ts, nanos), true
}

func codexLatestStartupTime(db *sql.DB, pidLo, pidHi string, minTS int64) time.Time {
	var ts, nanos int64
	err := db.QueryRow(
		`SELECT ts, ts_nanos
		 FROM logs
		 WHERE process_uuid >= ? AND process_uuid < ?
		   AND thread_id IS NULL
		   AND ts >= ?
		   AND target = 'codex_tui::app::startup'
		 ORDER BY ts DESC, ts_nanos DESC, id DESC
		 LIMIT 1`,
		pidLo, pidHi, minTS,
	).Scan(&ts, &nanos)
	if err != nil || ts <= 0 {
		return time.Time{}
	}
	return time.Unix(ts, nanos)
}

func codexConnectionIDForRMCP(db *sql.DB, tuiTime time.Time) string {
	sec := tuiTime.Unix()
	rows, err := db.Query(
		`SELECT ts, ts_nanos, feedback_log_body
		 FROM logs
		 WHERE ts BETWEEN ? AND ?
		   AND target = 'rmcp::service'
		   AND feedback_log_body LIKE '%server_name=codex_tui%'
		   AND feedback_log_body LIKE '%Service initialized as client%'
		   AND feedback_log_body LIKE '%app_server.connection_id=%'
		 ORDER BY ts ASC, ts_nanos ASC, id ASC
		 LIMIT 20`,
		sec-1, sec+1,
	)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()

	bestConn := ""
	bestAbs := 50*time.Millisecond + time.Nanosecond
	for rows.Next() {
		var (
			ts    int64
			nanos int64
			body  sql.NullString
		)
		if err := rows.Scan(&ts, &nanos, &body); err != nil {
			continue
		}
		connID := extractCodexConnectionID(body.String)
		if connID == "" {
			continue
		}
		abs := time.Unix(ts, nanos).Sub(tuiTime)
		if abs < 0 {
			abs = -abs
		}
		if abs < bestAbs {
			bestAbs = abs
			bestConn = connID
		}
	}
	if err := rows.Err(); err != nil {
		return ""
	}
	return bestConn
}

func codexThreadForConnection(db *sql.DB, connID string, tuiTime time.Time) string {
	sec := tuiTime.Unix()
	pattern := "%app_server.connection_id=" + connID + " %"
	rows, err := db.Query(
		`SELECT ts, ts_nanos, thread_id, feedback_log_body
		 FROM logs
		 WHERE ts BETWEEN ? AND ?
		   AND thread_id IS NOT NULL
		   AND feedback_log_body LIKE ?
		   AND feedback_log_body LIKE '%rpc.method="thread/%'
		 ORDER BY ts ASC, ts_nanos ASC, id ASC
		 LIMIT 20`,
		sec-2, sec+5, pattern,
	)
	if err != nil {
		return ""
	}
	defer func() { _ = rows.Close() }()

	bestID := ""
	bestAbs := 5*time.Second + time.Nanosecond
	for rows.Next() {
		var (
			ts    int64
			nanos int64
			tid   sql.NullString
			body  sql.NullString
		)
		if err := rows.Scan(&ts, &nanos, &tid, &body); err != nil {
			continue
		}
		if !tid.Valid || !isCodexID(tid.String) || !isCodexThreadLifecycleRPC(body.String) {
			continue
		}
		abs := time.Unix(ts, nanos).Sub(tuiTime)
		if abs < 0 {
			abs = -abs
		}
		if abs < bestAbs {
			bestAbs = abs
			bestID = tid.String
		}
	}
	if err := rows.Err(); err != nil {
		return ""
	}
	return bestID
}

func extractCodexConnectionID(body string) string {
	const key = "app_server.connection_id="
	i := strings.Index(body, key)
	if i < 0 {
		return ""
	}
	rest := body[i+len(key):]
	end := 0
	for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
		end++
	}
	if end == 0 {
		return ""
	}
	return rest[:end]
}

// isCodexThreadLifecycleRPC distinguishes user thread start/resume/fork spans
// from internal background RPCs (such as thread/name/set or title generation).
func isCodexThreadLifecycleRPC(body string) bool {
	return strings.Contains(body, `rpc.method="thread/start"`) ||
		strings.Contains(body, `rpc.method="thread/resume"`) ||
		strings.Contains(body, `rpc.method="thread/fork"`)
}

// codexThreadCwdAllows reports whether thread id is either not yet persisted
// in stateDB (brand-new thread before its first user turn) or belongs to cwd.
func codexThreadCwdAllows(stateDB *sql.DB, id, cwd string) bool {
	var rowCwd sql.NullString
	err := stateDB.QueryRow(`SELECT cwd FROM threads WHERE id = ? LIMIT 1`, id).Scan(&rowCwd)
	if err != nil || !rowCwd.Valid || rowCwd.String == "" {
		return true
	}
	return sameDir(rowCwd.String, cwd)
}

// codexResumeArgID returns the explicit thread UUID from a `codex resume <id>`
// argv, or "" when the command did not name a specific thread.
func codexResumeArgID(argv []string) string {
	idx := codexResumeArgIndex(argv)
	if idx < 0 {
		return ""
	}
	for i := idx + 1; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			if i+1 < len(argv) && isCodexID(argv[i+1]) {
				return argv[i+1]
			}
			return ""
		}
		if strings.HasPrefix(arg, "-") {
			if codexFlagTakesValue(arg) {
				i++
			}
			continue
		}
		if isCodexID(arg) {
			return arg
		}
		return ""
	}
	return ""
}

// codexHasResumeLastArg reports whether argv is a `codex resume --last`
// invocation without an explicit thread UUID.
func codexHasResumeLastArg(argv []string) bool {
	idx := codexResumeArgIndex(argv)
	if idx < 0 {
		return false
	}
	for i := idx + 1; i < len(argv); i++ {
		arg := argv[i]
		if arg == "--" {
			return false
		}
		if arg == "--last" {
			return true
		}
		if strings.HasPrefix(arg, "-") && codexFlagTakesValue(arg) {
			i++
		}
	}
	return false
}

func codexResumeArgIndex(argv []string) int {
	for i := 1; i < len(argv); i++ {
		if argv[i] == "--" {
			return -1
		}
		if strings.HasPrefix(argv[i], "-") {
			if codexFlagTakesValue(argv[i]) {
				i++
			}
			continue
		}
		if argv[i] == "resume" {
			return i
		}
		return -1
	}
	return -1
}

func codexFlagTakesValue(flag string) bool {
	if strings.Contains(flag, "=") {
		return false
	}
	switch flag {
	case "-m", "--model", "-c", "--config", "-C", "--cd",
		"-p", "--profile", "-s", "--sandbox", "-a", "--ask-for-approval",
		"--add-dir", "--image", "-i", "--local-provider", "--remote":
		return true
	default:
		return false
	}
}

// codexThreadFromState finds a Codex thread in state_*.sqlite matching cwd:
// either the most recently updated thread for `codex resume --last`, or the
// thread whose created_at_ms is closest to refTime for a newly started session.
func codexThreadFromState(codexHome, cwd string, refTime time.Time, resumeLast bool) string {
	if cwd == "" {
		return ""
	}
	statePath := codexLatestSQLite(codexHome, "state_")
	if statePath == "" {
		return ""
	}
	db, err := codexOpenReadOnlySQLite(statePath)
	if err != nil {
		return ""
	}
	defer func() { _ = db.Close() }()

	if resumeLast {
		rows, err := db.Query(
			`SELECT id, cwd FROM threads
			 WHERE archived = 0
			 ORDER BY updated_at DESC, id DESC
			 LIMIT 50`,
		)
		if err != nil {
			return ""
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, rowCwd string
			if err := rows.Scan(&id, &rowCwd); err != nil {
				continue
			}
			if isCodexID(id) && sameDir(rowCwd, cwd) {
				return id
			}
		}
		return ""
	}

	if refTime.IsZero() {
		return ""
	}
	loSec := refTime.Add(-10 * time.Second).Unix()
	hiSec := refTime.Add(15 * time.Second).Unix()
	rows, err := db.Query(
		`SELECT id, cwd, COALESCE(created_at_ms, created_at * 1000)
		 FROM threads
		 WHERE archived = 0 AND created_at BETWEEN ? AND ?
		 ORDER BY created_at DESC, id DESC
		 LIMIT 50`,
		loSec, hiSec,
	)
	if err != nil {
		// Older state_*.sqlite schemas may predate created_at_ms.
		rows, err = db.Query(
			`SELECT id, cwd, created_at * 1000
			 FROM threads
			 WHERE archived = 0 AND created_at BETWEEN ? AND ?
			 ORDER BY created_at DESC, id DESC
			 LIMIT 50`,
			loSec, hiSec,
		)
		if err != nil {
			return ""
		}
	}
	defer func() { _ = rows.Close() }()

	refMs := refTime.UnixMilli()
	bestID := ""
	bestAbs := int64(1 << 62)
	for rows.Next() {
		var (
			id        string
			rowCwd    string
			createdMs int64
		)
		if err := rows.Scan(&id, &rowCwd, &createdMs); err != nil {
			continue
		}
		if !isCodexID(id) || !sameDir(rowCwd, cwd) {
			continue
		}
		delta := createdMs - refMs
		if delta < -5000 || delta > 15000 {
			continue
		}
		abs := delta
		if abs < 0 {
			abs = -abs
		}
		if abs < bestAbs {
			bestAbs = abs
			bestID = id
		}
	}
	if err := rows.Err(); err != nil {
		return ""
	}
	return bestID
}

// recordCodexFound stores what the codex lookup found in the pane's agent
// record (spec 88 REQ-WCX-003), like the agy record of spec 83 REQ-WAG-001. An
// unchanged record is left untouched so periodic refreshes do not rewrite the
// file, and a failure is logged without failing the lookup.
func recordCodexFound(lanaHome, pane string, found agentFound) {
	if lanaHome == "" || found.ID == "" {
		return
	}
	if prev, ok := readAgentRecord(lanaHome, pane); ok &&
		prev.Agent == AgentCodex &&
		prev.ConversationID == found.ID &&
		prev.Home == found.ConfigDir {
		return
	}
	rec := AgentRecord{
		Agent:          AgentCodex,
		ConversationID: found.ID,
		Home:           found.ConfigDir,
		At:             time.Now(),
	}
	if err := WriteAgentRecord(lanaHome, pane, rec); err != nil {
		logf("record codex conversation: %v", err)
	}
}

// codexResumeLine is the Codex line for a CODEX_HOME, like agyResumeLine: a
// named account runs `env CODEX_HOME='<home>' codex <tail>`; home "" is the
// built-in account, `codex <tail>` (spec 88 REQ-WCX-004). A home that does not
// exist or cannot be single-quoted gives false, so the caller types the plain
// form.
func codexResumeLine(home, tail string) (string, bool) {
	if home == "" {
		return joinTail("codex", tail), true
	}
	if !safeConfigDir(home) || !isDir(home) {
		return "", false
	}
	return "env CODEX_HOME='" + home + "' codex " + tail, true
}

// shareCodexHome is the spec 88 REQ-WCX-002 link of a named account's shared
// items; tests may replace it.
var shareCodexHome = claudeshare.ShareCodexHome

// codexShareAllowed mirrors the agy share gate (spec 77 REQ-WRA-010): the main
// daemon on the owner's default Lana home, or LANA_SHARE_HISTORY=1. The core
// inherits the daemon's environment and LANA_HOME, so the gate holds here too.
func codexShareAllowed(lanaHome string) bool {
	if strings.TrimSpace(os.Getenv("LANA_SHARE_HISTORY")) == "1" {
		return true
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" || lanaHome == "" {
		return false
	}
	return filepath.Clean(lanaHome) == filepath.Join(home, ".lana")
}

// shareCodexAccount links a named Codex account's shared items to the owner's
// ~/.codex before a pane launches codex on it (spec 88 REQ-WCX-002), when the
// share gate allows. Fail-open: a failure is only logged and the launch goes
// on.
func shareCodexAccount(lanaHome, home string) {
	if home == "" || !codexShareAllowed(lanaHome) {
		return
	}
	owner := claudeshare.CodexOwnerHome()
	if owner == "" {
		return
	}
	if err := shareCodexHome(owner, home); err != nil {
		logf("share codex home: %v", err)
	}
}

// shareRestoredCodex links a restored codex pane's named account before its
// resume line is typed (spec 88 REQ-WCX-002). It reports whether the share ran;
// a failure never stops the resume.
func shareRestoredCodex(agent, home, lanaHome string) bool {
	if agent != AgentCodex || home == "" {
		return false
	}
	shareCodexAccount(lanaHome, home)
	return true
}
