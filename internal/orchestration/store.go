package orchestration

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Store is the durable persistence port for Spec 99 orchestration.
// store.Store (SQLite) implements this in production; MemStore implements it
// for in-memory runtimes and tests.
type Store interface {
	// Boards (project-scoped only).
	ListBoards(ctx context.Context, projectID string) ([]Board, error)
	GetBoard(ctx context.Context, projectID, boardID string) (Board, error)
	SaveBoard(ctx context.Context, board Board, version BoardVersion, ev *Event) error
	GetBoardVersion(ctx context.Context, projectID, boardID string, version int) (BoardVersion, error)
	ListBoardVersions(ctx context.Context, projectID, boardID string) ([]BoardVersion, error)

	// Tasks (project or workbench scoped).
	ListTasks(ctx context.Context, scopeKey string) ([]Task, int64, error)
	ListAllActiveTasks(ctx context.Context) ([]Task, error)
	// ListUncleanedTasks returns the Done tasks whose temporary files were not
	// removed yet.
	ListUncleanedTasks(ctx context.Context) ([]Task, error)
	GetTask(ctx context.Context, scopeKey, taskID string) (Task, error)
	// FindTaskByIDPrefix finds a task in any scope, without regard to letter case.
	FindTaskByIDPrefix(ctx context.Context, prefix string) (Task, error)
	SaveTask(ctx context.Context, task Task, expectedRevision int, events []Event, cmd *CommandRecord) (int64, error)
	AllocateTaskKey(ctx context.Context, scopeKey, preferredPrefix string) (string, error)

	// Events & cursors.
	ListEvents(ctx context.Context, scopeKey string, afterCursor int64, limit int) (events []Event, latestCursor int64, expired bool, err error)
	AppendEvent(ctx context.Context, ev Event) (Event, error)
	LatestCursor(ctx context.Context, scopeKey string) (int64, error)

	// Idempotent command receipts.
	GetCommand(ctx context.Context, scopeKey, commandID string) (CommandRecord, bool, error)
	SaveCommand(ctx context.Context, rec CommandRecord) error

	// Previews.
	SavePreview(ctx context.Context, preview Preview) error
	GetPreview(ctx context.Context, scopeKey, previewID string) (Preview, error)
	DeletePreview(ctx context.Context, scopeKey, previewID string) error

	// Settings.
	GetSettings(ctx context.Context, scopeKey string) (ScopeSettings, bool, error)
	SaveSettings(ctx context.Context, settings ScopeSettings, expectedRevision int, ev *Event, cmd *CommandRecord) error

	// Source session associations (for Claude Code / Workbench adoption & dedup).
	GetSourceAssociation(ctx context.Context, scopeKey, sourceSessionID, ownerTurnID string) (SourceAssociation, bool, error)
	FindActiveSourceAssociation(ctx context.Context, scopeKey, sourceSessionID string) (SourceAssociation, bool, error)
	SaveSourceAssociation(ctx context.Context, assoc SourceAssociation) error

	// Triggers & occurrence deduplication.
	ListTriggers(ctx context.Context, scopeKey string) ([]Trigger, error)
	ListAllTriggers(ctx context.Context) ([]Trigger, error)
	GetTrigger(ctx context.Context, scopeKey, triggerID string) (Trigger, error)
	SaveTrigger(ctx context.Context, trig Trigger) error
	DeleteTrigger(ctx context.Context, scopeKey, triggerID string) error
	RecordTriggerOccurrence(ctx context.Context, occurrenceKey, taskID string, at time.Time) (bool, string, error)

	// Remote receipts (Phase 7 destination durability).
	SaveRemoteReceipt(ctx context.Context, rec RemoteAttemptReceipt) error
	GetRemoteReceipt(ctx context.Context, attemptID string) (RemoteAttemptReceipt, bool, error)
	ListRemoteReceipts(ctx context.Context) ([]RemoteAttemptReceipt, error)
}

// RemoteAttemptReceipt records a destination device's durable receipt for a
// distributed execution attempt (REQ-OR-18).
type RemoteAttemptReceipt struct {
	Evidence        []Evidence     `json:"evidence,omitempty"`
	EvidenceErrors  []string       `json:"evidence_errors,omitempty"`
	ChangedFiles    []string       `json:"changed_files,omitempty"`
	AttemptID       string         `json:"attempt_id"`
	TaskID          string         `json:"task_id"`
	ScopeKey        string         `json:"scope_key"`
	NodeID          string         `json:"node_id"`
	AuthorityDevice string         `json:"authority_device"`
	DestinationID   string         `json:"destination_id"`
	DispatchKey     string         `json:"dispatch_key"`
	Generation      int64          `json:"generation"`
	WorkspacePath   string         `json:"workspace_path"`
	BaseRef         string         `json:"base_ref,omitempty"`
	CandidateRef    string         `json:"candidate_ref,omitempty"`
	State           string         `json:"state"` // accepted|running|completed|failed|canceling|canceled
	Summary         string         `json:"summary,omitempty"`
	Error           string         `json:"error,omitempty"`
	Outputs         map[string]any `json:"outputs,omitempty"`
	Usage           UsageMetrics   `json:"usage"`
	CreatedAt       time.Time      `json:"created_at"`
	UpdatedAt       time.Time      `json:"updated_at"`
}

// MemStore is a concurrency-safe in-memory implementation of Store.
type MemStore struct {
	mu            sync.RWMutex
	boards        map[string]map[string]Board         // projectID -> boardID -> Board
	boardVersions map[string]map[int]BoardVersion     // projectID+"/"+boardID -> version -> BoardVersion
	tasks         map[string]map[string]Task          // scopeKey -> taskID -> Task
	events        map[string][]Event                  // scopeKey -> ordered events
	cursors       map[string]int64                    // scopeKey -> latest cursor
	minCursors    map[string]int64                    // scopeKey -> oldest retained cursor
	commands      map[string]map[string]CommandRecord // scopeKey -> commandID -> CommandRecord
	previews      map[string]map[string]Preview       // scopeKey -> previewID -> Preview
	settings      map[string]ScopeSettings            // scopeKey -> ScopeSettings
	associations  map[string][]SourceAssociation      // scopeKey -> associations
	triggers      map[string]map[string]Trigger       // scopeKey -> triggerID -> Trigger
	occurrences   map[string]string                   // occurrenceKey -> taskID
	receipts      map[string]RemoteAttemptReceipt     // attemptID -> receipt
	keyPrefixes   map[string]string                   // scopeKey -> stable display prefix
	keySeqs       map[string]int64                    // scopeKey -> last allocated sequence
	maxEvents     int
}

// NewMemStore creates an empty in-memory orchestration store.
func NewMemStore() *MemStore {
	return &MemStore{
		boards:        map[string]map[string]Board{},
		boardVersions: map[string]map[int]BoardVersion{},
		tasks:         map[string]map[string]Task{},
		events:        map[string][]Event{},
		cursors:       map[string]int64{},
		minCursors:    map[string]int64{},
		commands:      map[string]map[string]CommandRecord{},
		previews:      map[string]map[string]Preview{},
		settings:      map[string]ScopeSettings{},
		associations:  map[string][]SourceAssociation{},
		triggers:      map[string]map[string]Trigger{},
		occurrences:   map[string]string{},
		receipts:      map[string]RemoteAttemptReceipt{},
		keyPrefixes:   map[string]string{},
		keySeqs:       map[string]int64{},
		maxEvents:     5000,
	}
}

// SetMaxEvents caps retained events per scope (used in tests to trigger expired cursors).
func (m *MemStore) SetMaxEvents(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if n > 0 {
		m.maxEvents = n
	}
}

func cloneJSON[T any](v T) T {
	b, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		return v
	}
	return out
}

func (m *MemStore) appendEventLocked(ev Event) Event {
	cur := m.cursors[ev.ScopeKey] + 1
	m.cursors[ev.ScopeKey] = cur
	ev.Cursor = cur
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now().UTC()
	}
	list := append(m.events[ev.ScopeKey], cloneJSON(ev))
	if m.maxEvents > 0 && len(list) > m.maxEvents {
		drop := len(list) - m.maxEvents
		list = list[drop:]
		m.minCursors[ev.ScopeKey] = list[0].Cursor
	} else if m.minCursors[ev.ScopeKey] == 0 {
		m.minCursors[ev.ScopeKey] = cur
	}
	m.events[ev.ScopeKey] = list
	return ev
}

func (m *MemStore) ListBoards(_ context.Context, projectID string) ([]Board, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	byID := m.boards[projectID]
	out := make([]Board, 0, len(byID))
	for _, b := range byID {
		out = append(out, cloneJSON(b))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDefault != out[j].IsDefault {
			return out[i].IsDefault
		}
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

func (m *MemStore) GetBoard(_ context.Context, projectID, boardID string) (Board, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.boards[projectID][boardID]
	if !ok {
		return Board{}, ErrNotFound
	}
	return cloneJSON(b), nil
}

func (m *MemStore) SaveBoard(_ context.Context, board Board, version BoardVersion, ev *Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.boards[board.ProjectID] == nil {
		m.boards[board.ProjectID] = map[string]Board{}
	}
	if board.IsDefault {
		for id, existing := range m.boards[board.ProjectID] {
			if id != board.ID && existing.IsDefault {
				existing.IsDefault = false
				m.boards[board.ProjectID][id] = existing
			}
		}
	}
	m.boards[board.ProjectID][board.ID] = cloneJSON(board)
	vk := board.ProjectID + "/" + board.ID
	if m.boardVersions[vk] == nil {
		m.boardVersions[vk] = map[int]BoardVersion{}
	}
	m.boardVersions[vk][version.Version] = cloneJSON(version)
	if ev != nil {
		m.appendEventLocked(*ev)
	}
	return nil
}

func (m *MemStore) GetBoardVersion(_ context.Context, projectID, boardID string, version int) (BoardVersion, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	vk := projectID + "/" + boardID
	v, ok := m.boardVersions[vk][version]
	if !ok {
		return BoardVersion{}, ErrNotFound
	}
	return cloneJSON(v), nil
}

func (m *MemStore) ListBoardVersions(_ context.Context, projectID, boardID string) ([]BoardVersion, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	vk := projectID + "/" + boardID
	vers := m.boardVersions[vk]
	out := make([]BoardVersion, 0, len(vers))
	for _, v := range vers {
		out = append(out, cloneJSON(v))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

func (m *MemStore) ListTasks(_ context.Context, scopeKey string) ([]Task, int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	byID := m.tasks[scopeKey]
	out := make([]Task, 0, len(byID))
	for _, t := range byID {
		ct := cloneJSON(t)
		ct.NormalizeSlices()
		out = append(out, ct)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, m.cursors[scopeKey], nil
}

func (m *MemStore) ListAllActiveTasks(_ context.Context) ([]Task, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Task
	for _, byID := range m.tasks {
		for _, t := range byID {
			if t.State.IsActive() {
				ct := cloneJSON(t)
				ct.NormalizeSlices()
				out = append(out, ct)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

func (m *MemStore) ListUncleanedTasks(_ context.Context) ([]Task, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Task
	for _, byID := range m.tasks {
		for _, t := range byID {
			if t.State == TaskDone && t.CleanedAt == nil {
				out = append(out, cloneJSON(t))
			}
		}
	}
	return out, nil
}

func (m *MemStore) GetTask(_ context.Context, scopeKey, taskID string) (Task, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.tasks[scopeKey][taskID]
	if !ok {
		return Task{}, ErrNotFound
	}
	ct := cloneJSON(t)
	ct.NormalizeSlices()
	return ct, nil
}

func (m *MemStore) FindTaskByIDPrefix(_ context.Context, prefix string) (Task, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, byID := range m.tasks {
		for id, t := range byID {
			if prefix != "" && strings.HasPrefix(strings.ToLower(id), strings.ToLower(prefix)) {
				ct := cloneJSON(t)
				ct.NormalizeSlices()
				return ct, nil
			}
		}
	}
	return Task{}, ErrNotFound
}

func (m *MemStore) SaveTask(_ context.Context, task Task, expectedRevision int, events []Event, cmd *CommandRecord) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	scopeKey := task.Scope.Key()
	if m.tasks[scopeKey] == nil {
		m.tasks[scopeKey] = map[string]Task{}
	}
	existing, exists := m.tasks[scopeKey][task.ID]
	if expectedRevision >= 0 {
		if !exists && expectedRevision != 0 {
			return 0, ErrStaleRevision
		}
		if exists && existing.Revision != expectedRevision {
			return 0, ErrStaleRevision
		}
	}
	// Preserve assigned display key once set (immutable per task — Round 2 Item H).
	if exists && existing.Key != "" {
		task.Key = existing.Key
	} else if !exists && strings.TrimSpace(task.Key) == "" {
		task.Key = m.allocateTaskKeyLocked(scopeKey, ScopeKeyPrefix(task.Scope, ""))
	}
	cursor := m.cursors[scopeKey]
	for _, ev := range events {
		ev.ScopeKey = scopeKey
		saved := m.appendEventLocked(ev)
		cursor = saved.Cursor
	}
	task.Cursor = cursor
	task.NormalizeSlices()
	m.tasks[scopeKey][task.ID] = cloneJSON(task)
	if cmd != nil && cmd.CommandID != "" {
		if m.commands[scopeKey] == nil {
			m.commands[scopeKey] = map[string]CommandRecord{}
		}
		m.commands[scopeKey][cmd.CommandID] = cloneJSON(*cmd)
	}
	return cursor, nil
}

func (m *MemStore) AllocateTaskKey(_ context.Context, scopeKey, preferredPrefix string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.allocateTaskKeyLocked(scopeKey, preferredPrefix), nil
}

func (m *MemStore) allocateTaskKeyLocked(scopeKey, preferredPrefix string) string {
	prefix := m.keyPrefixes[scopeKey]
	if prefix == "" {
		prefix = NormalizeKeyPrefix(preferredPrefix)
		m.keyPrefixes[scopeKey] = prefix
	}
	m.keySeqs[scopeKey]++
	return fmt.Sprintf("%s-%d", prefix, m.keySeqs[scopeKey])
}

// ScopeKeyPrefix derives a short 2-4 uppercase ASCII letter display prefix for
// a project or Workbench space (Round 2 Item H, e.g. "New Lana" -> "NL").
func ScopeKeyPrefix(scope Scope, displayName string) string {
	src := strings.TrimSpace(displayName)
	if src == "" {
		if scope.Kind == ScopeProject {
			src = scope.ProjectID
		} else {
			src = scope.SpaceID
		}
	}
	// Strip common internal prefixes like "proj_", "proj-", "space_", "space-".
	lower := strings.ToLower(src)
	for _, p := range []string{"project_", "project-", "proj_", "proj-", "space_", "space-", "wb_", "wb-"} {
		if strings.HasPrefix(lower, p) && len(src) > len(p) {
			src = src[len(p):]
			break
		}
	}
	// Split on non-alphanumeric separators to extract initials when 2+ words exist.
	words := strings.FieldsFunc(src, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9')
	})
	var letters []byte
	if len(words) >= 2 {
		for _, w := range words {
			for i := 0; i < len(w); i++ {
				ch := w[i]
				if ch >= 'a' && ch <= 'z' {
					ch -= 'a' - 'A'
				}
				if ch >= 'A' && ch <= 'Z' {
					letters = append(letters, ch)
					break
				}
			}
			if len(letters) >= 4 {
				break
			}
		}
	}
	if len(letters) < 2 {
		letters = letters[:0]
		for i := 0; i < len(src) && len(letters) < 3; i++ {
			ch := src[i]
			if ch >= 'a' && ch <= 'z' {
				ch -= 'a' - 'A'
			}
			if ch >= 'A' && ch <= 'Z' {
				letters = append(letters, ch)
			}
		}
	}
	return NormalizeKeyPrefix(string(letters))
}

// NormalizeKeyPrefix ensures a task display key prefix is 2-4 uppercase ASCII letters.
func NormalizeKeyPrefix(raw string) string {
	var out []byte
	for i := 0; i < len(raw) && len(out) < 4; i++ {
		ch := raw[i]
		if ch >= 'a' && ch <= 'z' {
			ch -= 'a' - 'A'
		}
		if ch >= 'A' && ch <= 'Z' {
			out = append(out, ch)
		}
	}
	if len(out) < 2 {
		return "TK"
	}
	return string(out)
}

func (m *MemStore) ListEvents(_ context.Context, scopeKey string, afterCursor int64, limit int) ([]Event, int64, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	latest := m.cursors[scopeKey]
	list := m.events[scopeKey]
	minCur := m.minCursors[scopeKey]
	expired := afterCursor > 0 && minCur > 1 && afterCursor < minCur-1
	if afterCursor > latest {
		return []Event{}, latest, false, nil
	}
	if limit <= 0 {
		limit = 200
	}
	out := make([]Event, 0)
	for _, ev := range list {
		if ev.Cursor > afterCursor {
			out = append(out, cloneJSON(ev))
			if len(out) >= limit {
				break
			}
		}
	}
	return out, latest, expired, nil
}

func (m *MemStore) AppendEvent(_ context.Context, ev Event) (Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.appendEventLocked(ev), nil
}

func (m *MemStore) LatestCursor(_ context.Context, scopeKey string) (int64, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cursors[scopeKey], nil
}

func (m *MemStore) GetCommand(_ context.Context, scopeKey, commandID string) (CommandRecord, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rec, ok := m.commands[scopeKey][commandID]
	if !ok {
		return CommandRecord{}, false, nil
	}
	return cloneJSON(rec), true, nil
}

func (m *MemStore) SaveCommand(_ context.Context, rec CommandRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.commands[rec.ScopeKey] == nil {
		m.commands[rec.ScopeKey] = map[string]CommandRecord{}
	}
	m.commands[rec.ScopeKey][rec.CommandID] = cloneJSON(rec)
	return nil
}

func (m *MemStore) SavePreview(_ context.Context, preview Preview) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.previews[preview.ScopeKey] == nil {
		m.previews[preview.ScopeKey] = map[string]Preview{}
	}
	m.previews[preview.ScopeKey][preview.ID] = cloneJSON(preview)
	return nil
}

func (m *MemStore) GetPreview(_ context.Context, scopeKey, previewID string) (Preview, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.previews[scopeKey][previewID]
	if !ok {
		return Preview{}, ErrStalePreview
	}
	return cloneJSON(p), nil
}

func (m *MemStore) DeletePreview(_ context.Context, scopeKey, previewID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.previews[scopeKey], previewID)
	return nil
}

func (m *MemStore) GetSettings(_ context.Context, scopeKey string) (ScopeSettings, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.settings[scopeKey]
	if !ok {
		return ScopeSettings{}, false, nil
	}
	return cloneJSON(st), true, nil
}

func (m *MemStore) SaveSettings(_ context.Context, settings ScopeSettings, expectedRevision int, ev *Event, cmd *CommandRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	existing, exists := m.settings[settings.ScopeKey]
	if expectedRevision >= 0 {
		if !exists && expectedRevision != 0 {
			return ErrStaleRevision
		}
		if exists && existing.Revision != expectedRevision {
			return ErrStaleRevision
		}
	}
	m.settings[settings.ScopeKey] = cloneJSON(settings)
	if ev != nil {
		ev.ScopeKey = settings.ScopeKey
		m.appendEventLocked(*ev)
	}
	if cmd != nil && cmd.CommandID != "" {
		if m.commands[settings.ScopeKey] == nil {
			m.commands[settings.ScopeKey] = map[string]CommandRecord{}
		}
		m.commands[settings.ScopeKey][cmd.CommandID] = cloneJSON(*cmd)
	}
	return nil
}

func (m *MemStore) GetSourceAssociation(_ context.Context, scopeKey, sourceSessionID, ownerTurnID string) (SourceAssociation, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, a := range m.associations[scopeKey] {
		if a.SourceSessionID == sourceSessionID && (ownerTurnID == "" || a.OwnerTurnID == ownerTurnID) {
			return cloneJSON(a), true, nil
		}
	}
	return SourceAssociation{}, false, nil
}

func (m *MemStore) FindActiveSourceAssociation(_ context.Context, scopeKey, sourceSessionID string) (SourceAssociation, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.associations[scopeKey]
	for i := len(list) - 1; i >= 0; i-- {
		a := list[i]
		if a.SourceSessionID != sourceSessionID {
			continue
		}
		if t, ok := m.tasks[scopeKey][a.TaskID]; ok && t.State.IsActive() {
			return cloneJSON(a), true, nil
		}
	}
	return SourceAssociation{}, false, nil
}

func (m *MemStore) SaveSourceAssociation(_ context.Context, assoc SourceAssociation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.associations[assoc.ScopeKey] = append(m.associations[assoc.ScopeKey], cloneJSON(assoc))
	return nil
}

func (m *MemStore) ListTriggers(_ context.Context, scopeKey string) ([]Trigger, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Trigger, 0, len(m.triggers[scopeKey]))
	for _, t := range m.triggers[scopeKey] {
		out = append(out, cloneJSON(t))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *MemStore) ListAllTriggers(_ context.Context) ([]Trigger, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Trigger
	for _, byID := range m.triggers {
		for _, t := range byID {
			out = append(out, cloneJSON(t))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (m *MemStore) GetTrigger(_ context.Context, scopeKey, triggerID string) (Trigger, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.triggers[scopeKey][triggerID]
	if !ok {
		return Trigger{}, ErrNotFound
	}
	return cloneJSON(t), nil
}

func (m *MemStore) SaveTrigger(_ context.Context, trig Trigger) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.triggers[trig.ScopeKey] == nil {
		m.triggers[trig.ScopeKey] = map[string]Trigger{}
	}
	m.triggers[trig.ScopeKey][trig.ID] = cloneJSON(trig)
	return nil
}

func (m *MemStore) DeleteTrigger(_ context.Context, scopeKey, triggerID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.triggers[scopeKey][triggerID]; !ok {
		return ErrNotFound
	}
	delete(m.triggers[scopeKey], triggerID)
	return nil
}

func (m *MemStore) RecordTriggerOccurrence(_ context.Context, occurrenceKey, taskID string, _ time.Time) (bool, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if existing, ok := m.occurrences[occurrenceKey]; ok {
		return false, existing, nil
	}
	m.occurrences[occurrenceKey] = taskID
	return true, taskID, nil
}

func (m *MemStore) SaveRemoteReceipt(_ context.Context, rec RemoteAttemptReceipt) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.receipts[rec.AttemptID] = cloneJSON(rec)
	return nil
}

func (m *MemStore) GetRemoteReceipt(_ context.Context, attemptID string) (RemoteAttemptReceipt, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.receipts[attemptID]
	if !ok {
		return RemoteAttemptReceipt{}, false, nil
	}
	return cloneJSON(r), true, nil
}

func (m *MemStore) ListRemoteReceipts(_ context.Context) ([]RemoteAttemptReceipt, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]RemoteAttemptReceipt, 0, len(m.receipts))
	for _, r := range m.receipts {
		out = append(out, cloneJSON(r))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}
