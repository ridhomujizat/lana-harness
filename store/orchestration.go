package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/internal/orchestration"
)

var _ orchestration.Store = (*Store)(nil)

func (s *Store) appendOrchEventTx(ctx context.Context, conn *sql.Conn, ev orchestration.Event) (orchestration.Event, error) {
	var latest int64
	if err := conn.QueryRowContext(ctx, "SELECT COALESCE(MAX(cursor), 0) FROM orchestration_events WHERE scope_key = ?", ev.ScopeKey).Scan(&latest); err != nil {
		return orchestration.Event{}, err
	}
	ev.Cursor = latest + 1
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	dataJSON := "{}"
	if ev.Data != nil {
		b, err := json.Marshal(ev.Data)
		if err != nil {
			return orchestration.Event{}, err
		}
		dataJSON = string(b)
	}
	_, err := conn.ExecContext(ctx,
		"INSERT INTO orchestration_events (scope_key, cursor, event_id, task_id, board_id, type, actor, revision, data_json, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		ev.ScopeKey, ev.Cursor, ev.ID, ev.TaskID, ev.BoardID, ev.Type, ev.Actor, ev.Revision, dataJSON, ev.CreatedAt.UnixMilli())
	return ev, err
}

func (s *Store) saveOrchCommandTx(ctx context.Context, conn *sql.Conn, cmd orchestration.CommandRecord) error {
	if cmd.CommandID == "" {
		return nil
	}
	ts := cmd.CreatedAt
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	resp := "{}"
	if len(cmd.Response) > 0 {
		resp = string(cmd.Response)
	}
	_, err := conn.ExecContext(ctx,
		"INSERT OR REPLACE INTO orchestration_commands (scope_key, command_id, actor, payload_hash, status_code, response_json, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)",
		cmd.ScopeKey, cmd.CommandID, cmd.Actor, cmd.PayloadHash, cmd.StatusCode, resp, ts.UnixMilli())
	return err
}

// ListBoards lists all boards belonging to projectID.
func (s *Store) ListBoards(ctx context.Context, projectID string) ([]orchestration.Board, error) {
	if err := s.assertOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT data_json, is_default FROM orchestration_boards WHERE project_id = ? ORDER BY is_default DESC, created_at ASC, board_id ASC",
		projectID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]orchestration.Board, 0)
	for rows.Next() {
		var raw string
		var isDefault bool
		if err := rows.Scan(&raw, &isDefault); err != nil {
			return nil, err
		}
		var b orchestration.Board
		if err := json.Unmarshal([]byte(raw), &b); err != nil {
			return nil, err
		}
		b.IsDefault = isDefault // the JSON keeps the value of its last save
		out = append(out, b)
	}
	return out, rows.Err()
}

// GetBoard retrieves a single project board.
func (s *Store) GetBoard(ctx context.Context, projectID, boardID string) (orchestration.Board, error) {
	if err := s.assertOpen(); err != nil {
		return orchestration.Board{}, err
	}
	var raw string
	var isDefault bool
	err := s.db.QueryRowContext(ctx, "SELECT data_json, is_default FROM orchestration_boards WHERE project_id = ? AND board_id = ?", projectID, boardID).Scan(&raw, &isDefault)
	if errors.Is(err, sql.ErrNoRows) {
		return orchestration.Board{}, orchestration.ErrNotFound
	}
	if err != nil {
		return orchestration.Board{}, err
	}
	var b orchestration.Board
	if err := json.Unmarshal([]byte(raw), &b); err != nil {
		return orchestration.Board{}, err
	}
	b.IsDefault = isDefault
	return b, nil
}

// SaveBoard atomically persists a board, its version snapshot and optional event.
func (s *Store) SaveBoard(ctx context.Context, board orchestration.Board, version orchestration.BoardVersion, ev *orchestration.Event) error {
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		if board.IsDefault {
			if _, err := conn.ExecContext(ctx, "UPDATE orchestration_boards SET is_default = 0 WHERE project_id = ? AND board_id <> ?", board.ProjectID, board.ID); err != nil {
				return err
			}
		}
		boardRaw, err := json.Marshal(board)
		if err != nil {
			return err
		}
		verRaw, err := json.Marshal(version)
		if err != nil {
			return err
		}
		isDef := 0
		if board.IsDefault {
			isDef = 1
		}
		if _, err := conn.ExecContext(ctx,
			"INSERT OR REPLACE INTO orchestration_boards (project_id, board_id, is_default, revision, version, data_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
			board.ProjectID, board.ID, isDef, board.Revision, board.Version, string(boardRaw), board.CreatedAt.UnixMilli(), board.UpdatedAt.UnixMilli()); err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx,
			"INSERT OR REPLACE INTO orchestration_board_versions (project_id, board_id, version, data_json, created_at) VALUES (?, ?, ?, ?, ?)",
			version.ProjectID, version.BoardID, version.Version, string(verRaw), version.CreatedAt.UnixMilli()); err != nil {
			return err
		}
		if ev != nil {
			if _, err := s.appendOrchEventTx(ctx, conn, *ev); err != nil {
				return err
			}
		}
		return nil
	})
}

// GetBoardVersion loads an immutable board version snapshot.
func (s *Store) GetBoardVersion(ctx context.Context, projectID, boardID string, version int) (orchestration.BoardVersion, error) {
	if err := s.assertOpen(); err != nil {
		return orchestration.BoardVersion{}, err
	}
	var raw string
	err := s.db.QueryRowContext(ctx,
		"SELECT data_json FROM orchestration_board_versions WHERE project_id = ? AND board_id = ? AND version = ?",
		projectID, boardID, version).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return orchestration.BoardVersion{}, orchestration.ErrNotFound
	}
	if err != nil {
		return orchestration.BoardVersion{}, err
	}
	var v orchestration.BoardVersion
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return orchestration.BoardVersion{}, err
	}
	return v, nil
}

// ListBoardVersions lists all saved versions of a board in ascending version order.
func (s *Store) ListBoardVersions(ctx context.Context, projectID, boardID string) ([]orchestration.BoardVersion, error) {
	if err := s.assertOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT data_json FROM orchestration_board_versions WHERE project_id = ? AND board_id = ? ORDER BY version ASC",
		projectID, boardID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []orchestration.BoardVersion
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var v orchestration.BoardVersion
		if err := json.Unmarshal([]byte(raw), &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// ListTasks returns all tasks in scopeKey along with the current scope cursor.
func (s *Store) ListTasks(ctx context.Context, scopeKey string) ([]orchestration.Task, int64, error) {
	if err := s.assertOpen(); err != nil {
		return nil, 0, err
	}
	// A concurrent save may be replayed, but its event must never be skipped.
	cur, err := s.LatestCursor(ctx, scopeKey)
	if err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT data_json FROM orchestration_tasks WHERE scope_key = ? ORDER BY created_at ASC, task_id ASC",
		scopeKey)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]orchestration.Task, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, 0, err
		}
		var t orchestration.Task
		if err := json.Unmarshal([]byte(raw), &t); err != nil {
			return nil, 0, err
		}
		t.NormalizeSlices()
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, cur, nil
}

// ListAllActiveTasks returns all non-terminal tasks across every scope for daemon reconciliation & scheduling.
func (s *Store) ListAllActiveTasks(ctx context.Context) ([]orchestration.Task, error) {
	return s.tasksWhere(ctx, "state NOT IN ('done', 'canceled')")
}

// ListUncleanedTasks returns the done tasks whose temporary files were not removed yet.
func (s *Store) ListUncleanedTasks(ctx context.Context) ([]orchestration.Task, error) {
	return s.tasksWhere(ctx, "state = 'done' AND json_extract(data_json, '$.cleaned_at') IS NULL")
}

// tasksWhere reads the tasks of every scope that meet a fixed condition.
func (s *Store) tasksWhere(ctx context.Context, where string) ([]orchestration.Task, error) {
	if err := s.assertOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT data_json FROM orchestration_tasks WHERE "+where+" ORDER BY created_at ASC, task_id ASC")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []orchestration.Task
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var t orchestration.Task
		if err := json.Unmarshal([]byte(raw), &t); err != nil {
			return nil, err
		}
		t.NormalizeSlices()
		out = append(out, t)
	}
	return out, rows.Err()
}

// FindTaskByIDPrefix finds a task in any scope, without regard to letter case.
func (s *Store) FindTaskByIDPrefix(ctx context.Context, prefix string) (orchestration.Task, error) {
	if err := s.assertOpen(); err != nil {
		return orchestration.Task{}, err
	}
	if prefix == "" {
		return orchestration.Task{}, orchestration.ErrNotFound
	}
	var raw string
	err := s.db.QueryRowContext(ctx,
		"SELECT data_json FROM orchestration_tasks WHERE substr(task_id, 1, ?) = ? COLLATE NOCASE LIMIT 1",
		len(prefix), prefix).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return orchestration.Task{}, orchestration.ErrNotFound
	}
	if err != nil {
		return orchestration.Task{}, err
	}
	var t orchestration.Task
	if err := json.Unmarshal([]byte(raw), &t); err != nil {
		return orchestration.Task{}, err
	}
	t.NormalizeSlices()
	return t, nil
}

// GetTask loads one task scoped strictly to scopeKey.
func (s *Store) GetTask(ctx context.Context, scopeKey, taskID string) (orchestration.Task, error) {
	if err := s.assertOpen(); err != nil {
		return orchestration.Task{}, err
	}
	var raw string
	err := s.db.QueryRowContext(ctx,
		"SELECT data_json FROM orchestration_tasks WHERE scope_key = ? AND task_id = ?",
		scopeKey, taskID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return orchestration.Task{}, orchestration.ErrNotFound
	}
	if err != nil {
		return orchestration.Task{}, err
	}
	var t orchestration.Task
	if err := json.Unmarshal([]byte(raw), &t); err != nil {
		return orchestration.Task{}, err
	}
	t.NormalizeSlices()
	return t, nil
}

func (s *Store) allocateTaskKeyTx(ctx context.Context, conn *sql.Conn, scopeKey, preferredPrefix string) (string, error) {
	var prefix string
	var nextSeq int64
	err := conn.QueryRowContext(ctx,
		"SELECT prefix, next_seq FROM orchestration_scope_counters WHERE scope_key = ?",
		scopeKey).Scan(&prefix, &nextSeq)
	if errors.Is(err, sql.ErrNoRows) {
		prefix = orchestration.NormalizeKeyPrefix(preferredPrefix)
		nextSeq = 1
		if _, ierr := conn.ExecContext(ctx,
			"INSERT INTO orchestration_scope_counters (scope_key, prefix, next_seq) VALUES (?, ?, ?)",
			scopeKey, prefix, nextSeq+1); ierr != nil {
			return "", ierr
		}
		return fmt.Sprintf("%s-%d", prefix, nextSeq), nil
	}
	if err != nil {
		return "", err
	}
	if _, uerr := conn.ExecContext(ctx,
		"UPDATE orchestration_scope_counters SET next_seq = ? WHERE scope_key = ?",
		nextSeq+1, scopeKey); uerr != nil {
		return "", uerr
	}
	return fmt.Sprintf("%s-%d", prefix, nextSeq), nil
}

// AllocateTaskKey atomically allocates the next short stable display key for
// scopeKey (e.g. "NL-12"), unique per project or Workbench space (Round 2 Item H).
func (s *Store) AllocateTaskKey(ctx context.Context, scopeKey, preferredPrefix string) (string, error) {
	var key string
	err := s.withWrite(ctx, func(conn *sql.Conn) error {
		var err error
		key, err = s.allocateTaskKeyTx(ctx, conn, scopeKey, preferredPrefix)
		return err
	})
	return key, err
}

// SaveTask atomically checks expectedRevision, publishes events, persists task
// state and records the idempotent command receipt in one SQLite transaction.
func (s *Store) SaveTask(ctx context.Context, task orchestration.Task, expectedRevision int, events []orchestration.Event, cmd *orchestration.CommandRecord) (int64, error) {
	var cursor int64
	err := s.withWrite(ctx, func(conn *sql.Conn) error {
		scopeKey := task.Scope.Key()
		var curRev int
		var existingKey string
		err := conn.QueryRowContext(ctx, "SELECT revision, task_key FROM orchestration_tasks WHERE scope_key = ? AND task_id = ?", scopeKey, task.ID).Scan(&curRev, &existingKey)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if expectedRevision >= 0 {
			if !exists && expectedRevision != 0 {
				return orchestration.ErrStaleRevision
			}
			if exists && curRev != expectedRevision {
				return orchestration.ErrStaleRevision
			}
		}
		// Assign key once on insert and preserve immutably on updates (Round 2 Item H).
		if exists && existingKey != "" {
			task.Key = existingKey
		} else if !exists && strings.TrimSpace(task.Key) == "" {
			k, kerr := s.allocateTaskKeyTx(ctx, conn, scopeKey, orchestration.ScopeKeyPrefix(task.Scope, ""))
			if kerr != nil {
				return kerr
			}
			task.Key = k
		}

		if err := conn.QueryRowContext(ctx, "SELECT COALESCE(MAX(cursor), 0) FROM orchestration_events WHERE scope_key = ?", scopeKey).Scan(&cursor); err != nil {
			return err
		}
		for _, ev := range events {
			ev.ScopeKey = scopeKey
			saved, err := s.appendOrchEventTx(ctx, conn, ev)
			if err != nil {
				return err
			}
			cursor = saved.Cursor
		}
		task.Cursor = cursor
		task.NormalizeSlices()
		raw, err := json.Marshal(task)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx,
			"INSERT OR REPLACE INTO orchestration_tasks (scope_key, task_id, task_key, board_id, state, revision, data_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
			scopeKey, task.ID, task.Key, task.BoardID, string(task.State), task.Revision, string(raw), task.CreatedAt.UnixMilli(), task.UpdatedAt.UnixMilli()); err != nil {
			return err
		}
		if cmd != nil && cmd.CommandID != "" {
			if err := s.saveOrchCommandTx(ctx, conn, *cmd); err != nil {
				return err
			}
		}
		return nil
	})
	return cursor, err
}

// ListEvents returns ordered events strictly after afterCursor for scopeKey.
func (s *Store) ListEvents(ctx context.Context, scopeKey string, afterCursor int64, limit int) ([]orchestration.Event, int64, bool, error) {
	if err := s.assertOpen(); err != nil {
		return nil, 0, false, err
	}
	var latest, oldest int64
	if err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(cursor), 0), COALESCE(MIN(cursor), 0) FROM orchestration_events WHERE scope_key = ?", scopeKey).Scan(&latest, &oldest); err != nil {
		return nil, 0, false, err
	}
	expired := afterCursor > 0 && oldest > 1 && afterCursor < oldest-1
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx,
		"SELECT cursor, event_id, scope_key, task_id, board_id, type, actor, revision, data_json, created_at FROM orchestration_events WHERE scope_key = ? AND cursor > ? ORDER BY cursor ASC LIMIT ?",
		scopeKey, afterCursor, limit)
	if err != nil {
		return nil, 0, false, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]orchestration.Event, 0)
	for rows.Next() {
		var ev orchestration.Event
		var dataJSON string
		var ts int64
		if err := rows.Scan(&ev.Cursor, &ev.ID, &ev.ScopeKey, &ev.TaskID, &ev.BoardID, &ev.Type, &ev.Actor, &ev.Revision, &dataJSON, &ts); err != nil {
			return nil, 0, false, err
		}
		ev.CreatedAt = time.UnixMilli(ts).UTC()
		if dataJSON != "" && dataJSON != "{}" {
			_ = json.Unmarshal([]byte(dataJSON), &ev.Data)
		}
		out = append(out, ev)
	}
	return out, latest, expired, rows.Err()
}

// AppendEvent appends a single scoped event.
func (s *Store) AppendEvent(ctx context.Context, ev orchestration.Event) (orchestration.Event, error) {
	var saved orchestration.Event
	err := s.withWrite(ctx, func(conn *sql.Conn) error {
		var err error
		saved, err = s.appendOrchEventTx(ctx, conn, ev)
		return err
	})
	return saved, err
}

// LatestCursor returns the latest monotonic event cursor for scopeKey.
func (s *Store) LatestCursor(ctx context.Context, scopeKey string) (int64, error) {
	if err := s.assertOpen(); err != nil {
		return 0, err
	}
	var cur int64
	err := s.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(cursor), 0) FROM orchestration_events WHERE scope_key = ?", scopeKey).Scan(&cur)
	return cur, err
}

// GetCommand retrieves an idempotent command receipt.
func (s *Store) GetCommand(ctx context.Context, scopeKey, commandID string) (orchestration.CommandRecord, bool, error) {
	if err := s.assertOpen(); err != nil {
		return orchestration.CommandRecord{}, false, err
	}
	var rec orchestration.CommandRecord
	var resp string
	var ts int64
	err := s.db.QueryRowContext(ctx,
		"SELECT scope_key, command_id, actor, payload_hash, status_code, response_json, created_at FROM orchestration_commands WHERE scope_key = ? AND command_id = ?",
		scopeKey, commandID).Scan(&rec.ScopeKey, &rec.CommandID, &rec.Actor, &rec.PayloadHash, &rec.StatusCode, &resp, &ts)
	if errors.Is(err, sql.ErrNoRows) {
		return orchestration.CommandRecord{}, false, nil
	}
	if err != nil {
		return orchestration.CommandRecord{}, false, err
	}
	rec.Response = json.RawMessage(resp)
	rec.CreatedAt = time.UnixMilli(ts).UTC()
	return rec, true, nil
}

// SaveCommand persists an idempotent command receipt.
func (s *Store) SaveCommand(ctx context.Context, rec orchestration.CommandRecord) error {
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		return s.saveOrchCommandTx(ctx, conn, rec)
	})
}

// SavePreview persists an impact preview bound to actor, scope and revisions.
func (s *Store) SavePreview(ctx context.Context, preview orchestration.Preview) error {
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		raw, err := json.Marshal(preview)
		if err != nil {
			return err
		}
		_, err = conn.ExecContext(ctx,
			"INSERT OR REPLACE INTO orchestration_previews (scope_key, preview_id, data_json, expires_at, created_at) VALUES (?, ?, ?, ?, ?)",
			preview.ScopeKey, preview.ID, string(raw), preview.ExpiresAt.UnixMilli(), preview.CreatedAt.UnixMilli())
		return err
	})
}

// GetPreview loads a saved preview.
func (s *Store) GetPreview(ctx context.Context, scopeKey, previewID string) (orchestration.Preview, error) {
	if err := s.assertOpen(); err != nil {
		return orchestration.Preview{}, err
	}
	var raw string
	err := s.db.QueryRowContext(ctx,
		"SELECT data_json FROM orchestration_previews WHERE scope_key = ? AND preview_id = ?",
		scopeKey, previewID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return orchestration.Preview{}, orchestration.ErrStalePreview
	}
	if err != nil {
		return orchestration.Preview{}, err
	}
	var p orchestration.Preview
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return orchestration.Preview{}, err
	}
	return p, nil
}

// DeletePreview deletes a consumed preview.
func (s *Store) DeletePreview(ctx context.Context, scopeKey, previewID string) error {
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, "DELETE FROM orchestration_previews WHERE scope_key = ? AND preview_id = ?", scopeKey, previewID)
		return err
	})
}

// GetSettings loads the scoped orchestration settings document.
func (s *Store) GetSettings(ctx context.Context, scopeKey string) (orchestration.ScopeSettings, bool, error) {
	if err := s.assertOpen(); err != nil {
		return orchestration.ScopeSettings{}, false, err
	}
	var raw string
	err := s.db.QueryRowContext(ctx, "SELECT data_json FROM orchestration_settings WHERE scope_key = ?", scopeKey).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return orchestration.ScopeSettings{}, false, nil
	}
	if err != nil {
		return orchestration.ScopeSettings{}, false, err
	}
	var st orchestration.ScopeSettings
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return orchestration.ScopeSettings{}, false, err
	}
	return st, true, nil
}

// SaveSettings atomically checks expectedRevision and saves settings + event + command.
func (s *Store) SaveSettings(ctx context.Context, settings orchestration.ScopeSettings, expectedRevision int, ev *orchestration.Event, cmd *orchestration.CommandRecord) error {
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		var curRev int
		err := conn.QueryRowContext(ctx, "SELECT revision FROM orchestration_settings WHERE scope_key = ?", settings.ScopeKey).Scan(&curRev)
		exists := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if expectedRevision >= 0 {
			if !exists && expectedRevision != 0 {
				return orchestration.ErrStaleRevision
			}
			if exists && curRev != expectedRevision {
				return orchestration.ErrStaleRevision
			}
		}
		raw, err := json.Marshal(settings)
		if err != nil {
			return err
		}
		if _, err := conn.ExecContext(ctx,
			"INSERT OR REPLACE INTO orchestration_settings (scope_key, revision, data_json, updated_at) VALUES (?, ?, ?, ?)",
			settings.ScopeKey, settings.Revision, string(raw), settings.UpdatedAt.UnixMilli()); err != nil {
			return err
		}
		if ev != nil {
			ev.ScopeKey = settings.ScopeKey
			if _, err := s.appendOrchEventTx(ctx, conn, *ev); err != nil {
				return err
			}
		}
		if cmd != nil && cmd.CommandID != "" {
			if err := s.saveOrchCommandTx(ctx, conn, *cmd); err != nil {
				return err
			}
		}
		return nil
	})
}

// GetSourceAssociation finds an existing source session/turn -> task link.
func (s *Store) GetSourceAssociation(ctx context.Context, scopeKey, sourceSessionID, ownerTurnID string) (orchestration.SourceAssociation, bool, error) {
	if err := s.assertOpen(); err != nil {
		return orchestration.SourceAssociation{}, false, err
	}
	var a orchestration.SourceAssociation
	var ts int64
	var err error
	if ownerTurnID != "" {
		err = s.db.QueryRowContext(ctx,
			"SELECT scope_key, source_session_id, owner_turn_id, task_id, workspace, created_at FROM orchestration_source_associations WHERE scope_key = ? AND source_session_id = ? AND owner_turn_id = ? ORDER BY id DESC LIMIT 1",
			scopeKey, sourceSessionID, ownerTurnID).Scan(&a.ScopeKey, &a.SourceSessionID, &a.OwnerTurnID, &a.TaskID, &a.Workspace, &ts)
	} else {
		err = s.db.QueryRowContext(ctx,
			"SELECT scope_key, source_session_id, owner_turn_id, task_id, workspace, created_at FROM orchestration_source_associations WHERE scope_key = ? AND source_session_id = ? ORDER BY id DESC LIMIT 1",
			scopeKey, sourceSessionID).Scan(&a.ScopeKey, &a.SourceSessionID, &a.OwnerTurnID, &a.TaskID, &a.Workspace, &ts)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return orchestration.SourceAssociation{}, false, nil
	}
	if err != nil {
		return orchestration.SourceAssociation{}, false, err
	}
	a.CreatedAt = time.UnixMilli(ts).UTC()
	return a, true, nil
}

// FindActiveSourceAssociation finds the latest active (non-terminal) task bound to sourceSessionID in scopeKey.
func (s *Store) FindActiveSourceAssociation(ctx context.Context, scopeKey, sourceSessionID string) (orchestration.SourceAssociation, bool, error) {
	if err := s.assertOpen(); err != nil {
		return orchestration.SourceAssociation{}, false, err
	}
	var a orchestration.SourceAssociation
	var ts int64
	err := s.db.QueryRowContext(ctx,
		`SELECT a.scope_key, a.source_session_id, a.owner_turn_id, a.task_id, a.workspace, a.created_at
		 FROM orchestration_source_associations a
		 JOIN orchestration_tasks t ON t.scope_key = a.scope_key AND t.task_id = a.task_id
		 WHERE a.scope_key = ? AND a.source_session_id = ? AND t.state NOT IN ('done', 'canceled')
		 ORDER BY a.id DESC LIMIT 1`,
		scopeKey, sourceSessionID).Scan(&a.ScopeKey, &a.SourceSessionID, &a.OwnerTurnID, &a.TaskID, &a.Workspace, &ts)
	if errors.Is(err, sql.ErrNoRows) {
		return orchestration.SourceAssociation{}, false, nil
	}
	if err != nil {
		return orchestration.SourceAssociation{}, false, err
	}
	a.CreatedAt = time.UnixMilli(ts).UTC()
	return a, true, nil
}

// SaveSourceAssociation persists a session -> task link.
func (s *Store) SaveSourceAssociation(ctx context.Context, assoc orchestration.SourceAssociation) error {
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		ts := assoc.CreatedAt
		if ts.IsZero() {
			ts = time.Now().UTC()
		}
		_, err := conn.ExecContext(ctx,
			"INSERT INTO orchestration_source_associations (scope_key, source_session_id, owner_turn_id, task_id, workspace, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			assoc.ScopeKey, assoc.SourceSessionID, assoc.OwnerTurnID, assoc.TaskID, assoc.Workspace, ts.UnixMilli())
		return err
	})
}

// ListTriggers lists triggers configured for scopeKey.
func (s *Store) ListTriggers(ctx context.Context, scopeKey string) ([]orchestration.Trigger, error) {
	if err := s.assertOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT data_json FROM orchestration_triggers WHERE scope_key = ? ORDER BY trigger_id ASC", scopeKey)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := make([]orchestration.Trigger, 0)
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var t orchestration.Trigger
		if err := json.Unmarshal([]byte(raw), &t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ListAllTriggers returns all triggers across scopes for the scheduler tick.
func (s *Store) ListAllTriggers(ctx context.Context) ([]orchestration.Trigger, error) {
	if err := s.assertOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT data_json FROM orchestration_triggers WHERE enabled = 1 ORDER BY trigger_id ASC")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []orchestration.Trigger
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var t orchestration.Trigger
		if err := json.Unmarshal([]byte(raw), &t); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetTrigger loads one trigger.
func (s *Store) GetTrigger(ctx context.Context, scopeKey, triggerID string) (orchestration.Trigger, error) {
	if err := s.assertOpen(); err != nil {
		return orchestration.Trigger{}, err
	}
	var raw string
	err := s.db.QueryRowContext(ctx, "SELECT data_json FROM orchestration_triggers WHERE scope_key = ? AND trigger_id = ?", scopeKey, triggerID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return orchestration.Trigger{}, orchestration.ErrNotFound
	}
	if err != nil {
		return orchestration.Trigger{}, err
	}
	var t orchestration.Trigger
	if err := json.Unmarshal([]byte(raw), &t); err != nil {
		return orchestration.Trigger{}, err
	}
	return t, nil
}

// SaveTrigger inserts or updates a trigger.
func (s *Store) SaveTrigger(ctx context.Context, trig orchestration.Trigger) error {
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		raw, err := json.Marshal(trig)
		if err != nil {
			return err
		}
		en := 0
		if trig.Enabled {
			en = 1
		}
		_, err = conn.ExecContext(ctx,
			"INSERT OR REPLACE INTO orchestration_triggers (scope_key, trigger_id, enabled, data_json, updated_at) VALUES (?, ?, ?, ?, ?)",
			trig.ScopeKey, trig.ID, en, string(raw), trig.UpdatedAt.UnixMilli())
		return err
	})
}

// DeleteTrigger deletes a trigger.
func (s *Store) DeleteTrigger(ctx context.Context, scopeKey, triggerID string) error {
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		res, err := conn.ExecContext(ctx, "DELETE FROM orchestration_triggers WHERE scope_key = ? AND trigger_id = ?", scopeKey, triggerID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return orchestration.ErrNotFound
		}
		return nil
	})
}

// RecordTriggerOccurrence atomically deduplicates a trigger firing by occurrenceKey.
func (s *Store) RecordTriggerOccurrence(ctx context.Context, occurrenceKey, taskID string, at time.Time) (bool, string, error) {
	var inserted bool
	var existingID string
	err := s.withWrite(ctx, func(conn *sql.Conn) error {
		err := conn.QueryRowContext(ctx, "SELECT task_id FROM orchestration_trigger_occurrences WHERE occurrence_key = ?", occurrenceKey).Scan(&existingID)
		if err == nil {
			inserted = false
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := conn.ExecContext(ctx, "INSERT INTO orchestration_trigger_occurrences (occurrence_key, task_id, created_at) VALUES (?, ?, ?)", occurrenceKey, taskID, at.UnixMilli()); err != nil {
			return err
		}
		inserted = true
		existingID = taskID
		return nil
	})
	return inserted, existingID, err
}

// SaveRemoteReceipt persists a destination device's attempt receipt.
func (s *Store) SaveRemoteReceipt(ctx context.Context, rec orchestration.RemoteAttemptReceipt) error {
	return s.withWrite(ctx, func(conn *sql.Conn) error {
		raw, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		var current string
		err = conn.QueryRowContext(ctx, "SELECT data_json FROM orchestration_remote_receipts WHERE attempt_id = ?", rec.AttemptID).Scan(&current)
		if err == nil {
			var prev orchestration.RemoteAttemptReceipt
			if err := json.Unmarshal([]byte(current), &prev); err != nil {
				return err
			}
			// Compare inside BEGIN IMMEDIATE so stale writers cannot undo a cancellation.
			sameRun := prev.Generation == rec.Generation && prev.DispatchKey == rec.DispatchKey
			finish := sameRun && (prev.State == "running" || prev.State == "accepted") && rec.State != "running" && rec.State != "accepted"
			cancel := sameRun && prev.State == "canceling" && rec.State == "canceled"
			start := rec.State == "running" && (sameRun && prev.State == "accepted" ||
				rec.Generation > prev.Generation && (prev.State == "completed" || prev.State == "failed"))
			if prev.AuthorityDevice != rec.AuthorityDevice || (!finish && !cancel && !start) {
				return orchestration.ErrControlConflict
			}
			_, err = conn.ExecContext(ctx, "UPDATE orchestration_remote_receipts SET data_json = ?, created_at = ?, updated_at = ? WHERE attempt_id = ?", string(raw), rec.CreatedAt.UnixMilli(), rec.UpdatedAt.UnixMilli(), rec.AttemptID)
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		_, err = conn.ExecContext(ctx,
			"INSERT INTO orchestration_remote_receipts (attempt_id, data_json, created_at, updated_at) VALUES (?, ?, ?, ?)",
			rec.AttemptID, string(raw), rec.CreatedAt.UnixMilli(), rec.UpdatedAt.UnixMilli())
		return err
	})
}

// GetRemoteReceipt loads a remote attempt receipt.
func (s *Store) GetRemoteReceipt(ctx context.Context, attemptID string) (orchestration.RemoteAttemptReceipt, bool, error) {
	if err := s.assertOpen(); err != nil {
		return orchestration.RemoteAttemptReceipt{}, false, err
	}
	var raw string
	err := s.db.QueryRowContext(ctx, "SELECT data_json FROM orchestration_remote_receipts WHERE attempt_id = ?", attemptID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return orchestration.RemoteAttemptReceipt{}, false, nil
	}
	if err != nil {
		return orchestration.RemoteAttemptReceipt{}, false, err
	}
	var rec orchestration.RemoteAttemptReceipt
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return orchestration.RemoteAttemptReceipt{}, false, err
	}
	return rec, true, nil
}

// ListRemoteReceipts returns all persisted remote receipts.
func (s *Store) ListRemoteReceipts(ctx context.Context) ([]orchestration.RemoteAttemptReceipt, error) {
	if err := s.assertOpen(); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, "SELECT data_json FROM orchestration_remote_receipts ORDER BY created_at ASC")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []orchestration.RemoteAttemptReceipt
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var rec orchestration.RemoteAttemptReceipt
		if err := json.Unmarshal([]byte(raw), &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

// HasChatPeers checks for overlapping tasks from the same project chat.
func (s *Store) HasChatPeers(ctx context.Context, task orchestration.Task, minimum int) (bool, error) {
	if err := s.assertOpen(); err != nil {
		return false, err
	}
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM (
  SELECT 1 FROM orchestration_tasks
  WHERE scope_key=? AND task_id<>? AND created_at<=?
   AND (state NOT IN ('done','canceled') OR updated_at>=?)
   AND json_extract(data_json,'$.source_session_id')=?
  LIMIT ?)`, task.Scope.Key(), task.ID, task.UpdatedAt.UnixMilli(), task.CreatedAt.UnixMilli(), task.SourceSessionID, minimum).Scan(&count)
	return count >= minimum, err
}

// HasOpenChatPeers reports whether an overlapping peer in the same project chat
// is still open and holds back the closing notice.
func (s *Store) HasOpenChatPeers(ctx context.Context, task orchestration.Task) (bool, error) {
	if err := s.assertOpen(); err != nil {
		return false, err
	}
	var count int
	err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM (
  SELECT 1 FROM orchestration_tasks
  WHERE scope_key=? AND task_id<>? AND created_at<=?
   AND json_extract(data_json,'$.source_session_id')=?
   AND state<>'todo'
   AND (state NOT IN ('done','canceled','failed') OR updated_at>?)
  LIMIT 1)`, task.Scope.Key(), task.ID, task.UpdatedAt.UnixMilli(), task.SourceSessionID, task.UpdatedAt.UnixMilli()).Scan(&count)
	return count > 0, err
}
