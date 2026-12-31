package agentcontrol

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/pathguard"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/gitinfo"
	"github.com/ridhomujizat/lana-harness/internal/workbench/livechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/preview"
)

const (
	// maxNameRunes is the longest list name (API-WBA-003).
	maxNameRunes = 40
	// maxAssignmentBytes is the longest first message (API-WBA-003).
	maxAssignmentBytes = 32 << 10
)

// StartInput is the start action of the tool (API-WBA-003).
type StartInput struct {
	Agent         string
	Name          string
	Folder        string
	Assignment    string
	Branch        string
	InPlaceQuote  string
	FullAutoQuote string
}

// SendInput is the send action of the tool (API-WBA-003).
type SendInput struct {
	Text          string
	FullAutoQuote string
}

// Service owns the coding agent records and decides every action.
type Service struct {
	opts Options
	log  *slog.Logger
	now  func() time.Time

	home      string
	ownerHome string
	core      Core
	config    Config
	owner     OwnerMessages
	hardline  Hardline
	git       *gitinfo.Runner

	readyTimeout time.Duration
	readyPoll    time.Duration

	mu       sync.Mutex
	records  map[string]*Record
	order    []string
	chats    map[string]*ChatState
	repoLock map[string]*sync.Mutex

	classifier Classifier
	loadErr    error
}

// NewService builds the service over its ports and loads the store.
func NewService(opts Options) (*Service, error) {
	home := strings.TrimSpace(opts.Home)
	if home == "" {
		home = strings.TrimSpace(os.Getenv("LANA_HOME"))
	}
	if home == "" {
		if userHome, err := os.UserHomeDir(); err == nil && userHome != "" {
			home = filepath.Join(userHome, ".lana")
		}
	}
	if home == "" {
		return nil, errors.New("agentcontrol: no LANA_HOME")
	}
	home = filepath.Clean(home)
	ownerHome := strings.TrimSpace(opts.OwnerHome)
	if ownerHome == "" {
		if userHome, err := os.UserHomeDir(); err == nil {
			ownerHome = userHome
		}
	}
	if ownerHome != "" {
		ownerHome = filepath.Clean(ownerHome)
	}
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	runner := opts.Git
	if runner == nil {
		runner = gitinfo.NewRunner(preview.NewPolicy(ownerHome, []string{os.TempDir(), home}))
	}
	s := &Service{
		opts: opts, log: log, now: now, home: home, ownerHome: ownerHome,
		core: opts.Core, config: opts.Config, owner: opts.OwnerMessages,
		hardline: opts.Hardline, git: runner,
		records: map[string]*Record{}, chats: map[string]*ChatState{},
		repoLock:   map[string]*sync.Mutex{},
		classifier: Classifier{Hardline: opts.Hardline, Home: ownerHome},
	}
	if s.readyTimeout = opts.ReadyTimeout; s.readyTimeout <= 0 {
		s.readyTimeout = 60 * time.Second
	}
	if s.readyPoll = opts.ReadyPoll; s.readyPoll <= 0 {
		s.readyPoll = 100 * time.Millisecond
	}
	doc, err := loadStore(home, log)
	if err != nil {
		s.loadErr = err
		log.Warn("agentcontrol: store load failed", "error", err)
		doc = emptyStore()
	}
	for _, rec := range doc.Records {
		if _, exists := s.records[rec.ID]; exists {
			continue
		}
		s.records[rec.ID] = rec
		s.order = append(s.order, rec.ID)
	}
	if doc.Chats != nil {
		s.chats = doc.Chats
	}
	return s, nil
}

// Home returns the LANA_HOME the service uses.
func (s *Service) Home() string { return s.home }

// nowTime returns the clock in UTC (API-WBA contract: times are RFC 3339 UTC).
func (s *Service) nowTime() time.Time { return s.now().UTC() }

// LoadError returns the store load error, when the file was quarantined.
func (s *Service) LoadError() error { return s.loadErr }

// StorePath returns the store file path.
func (s *Service) StorePath() string { return storePath(s.home) }

// orderedRecordsLocked returns the records in store order. The caller holds
// s.mu.
func (s *Service) orderedRecordsLocked() []*Record {
	out := make([]*Record, 0, len(s.order))
	for _, id := range s.order {
		if rec := s.records[id]; rec != nil {
			out = append(out, rec)
		}
	}
	return out
}

// saveLocked writes the current records and chats. The caller holds s.mu.
func (s *Service) saveLocked() error {
	doc := &storeFile{
		Version: storeVersion,
		Records: s.orderedRecordsLocked(),
		Chats:   s.chats,
	}
	if err := writeStore(s.home, doc); err != nil {
		s.log.Warn("agentcontrol: store save failed", "error", err)
		return err
	}
	return nil
}

// deleteRecordLocked removes a record and its order entry. The caller holds
// s.mu.
func (s *Service) deleteRecordLocked(id string) {
	delete(s.records, id)
	for i, existing := range s.order {
		if existing == id {
			s.order = append(s.order[:i], s.order[i+1:]...)
			break
		}
	}
}

func (s *Service) repoMutex(repo string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.repoLock[repo]
	if m == nil {
		m = &sync.Mutex{}
		s.repoLock[repo] = m
	}
	return m
}

func (s *Service) chatStateLocked(chat string) *ChatState {
	if chat == "" {
		return nil
	}
	cs := s.chats[chat]
	if cs == nil {
		cs = &ChatState{}
		s.chats[chat] = cs
	}
	return cs
}

// ChatLocked reports whether a chat lost Workbench control (REQ-WBA-050).
func (s *Service) ChatLocked(chat string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cs := s.chats[chat]
	return cs != nil && cs.Locked
}

// SetLocked saves whether a chat may control coding agents.
func (s *Service) SetLocked(chat string, locked bool) error {
	if chat == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cs := s.chatStateLocked(chat)
	if cs.Locked == locked {
		return nil
	}
	cs.Locked = locked
	return s.saveLocked()
}

// ChatFor returns the chat's stored state.
func (s *Service) ChatFor(chat string) ChatState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cs := s.chats[chat]; cs != nil {
		return *cs
	}
	return ChatState{}
}

// UpdateChat changes one chat state and saves it.
func (s *Service) UpdateChat(chat string, fn func(*ChatState)) error {
	if chat == "" || fn == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s.chatStateLocked(chat))
	return s.saveLocked()
}

// agentWorkbenchLocked returns the agent's Workbench config normalized and
// whether the feature is on. The caller holds s.mu (or is NewService).
func (s *Service) agentWorkbenchLocked(agent string) (core.WorkbenchConfig, bool) {
	if s.config == nil || agent == "" {
		return core.DefaultWorkbenchConfig(), false
	}
	ac, ok := s.config.Agent(agent)
	if !ok || ac.Workbench == nil {
		return core.DefaultWorkbenchConfig(), false
	}
	wb := ac.Workbench.Normalized()
	return wb, wb.Enabled
}

// requireFeatureLocked refuses an action of a Lana agent whose Workbench tab
// is off (REQ-WBA-004, REQ-WBA-010).
func (s *Service) requireFeatureLocked(call Caller) (core.WorkbenchConfig, error) {
	if call.Owner {
		if s.config != nil && call.Agent != "" {
			if ac, ok := s.config.Agent(call.Agent); ok && ac.Workbench != nil {
				return ac.Workbench.Normalized(), nil
			}
		}
		return core.DefaultWorkbenchConfig(), nil
	}
	if call.Agent == "" {
		return core.WorkbenchConfig{}, Refuse(CodeWorkbenchOff, "the Workbench feature is off")
	}
	wb, enabled := s.agentWorkbenchLocked(call.Agent)
	if !enabled {
		return wb, Refuse(CodeWorkbenchOff, "the Workbench feature is off for agent %q", call.Agent)
	}
	return wb, nil
}

func (s *Service) checkLockedLocked(call Caller) error {
	if cs := s.chats[call.Chat]; cs != nil && cs.Locked {
		return Refuse(CodeControlLocked, "this device does not have Workbench control")
	}
	return nil
}

func (s *Service) notFound(id string) error {
	return Refuse(CodeNotFound, "coding agent %q was not found", id)
}

// lookupAccessLocked returns the record when caller may see or control it.
// Ownership is the record's Lana agent, never its Workbench labels
// (REQ-WBA-013). The caller holds s.mu.
func (s *Service) lookupAccessLocked(call Caller, id string) (*Record, error) {
	rec := s.records[id]
	if rec == nil {
		return nil, s.notFound(id)
	}
	if call.Owner {
		if rec.Chat != call.Chat {
			return nil, s.notFound(id)
		}
		return rec, nil
	}
	if rec.LanaAgent != call.Agent {
		return nil, s.notFound(id)
	}
	return rec, nil
}

func (s *Service) providerLocked(name string) core.ProviderConfig {
	if s.config == nil || name == "" {
		return core.ProviderConfig{}
	}
	cfg, _ := s.config.Provider(name)
	return cfg
}

func (s *Service) maxAgents(wb core.WorkbenchConfig) int {
	if wb.MaxAgents < core.WorkbenchMinMaxAgents || wb.MaxAgents > core.WorkbenchMaxMaxAgents {
		return core.WorkbenchDefaultMaxAgents
	}
	return wb.MaxAgents
}

func (s *Service) activeForAgentLocked(agent string) []*Record {
	var out []*Record
	for _, rec := range s.records {
		if rec.LanaAgent == agent && Active(rec.State) {
			out = append(out, rec)
		}
	}
	return out
}

func (s *Service) limitRefusalLocked(agent string, max int) error {
	active := s.activeForAgentLocked(agent)
	names := make([]string, 0, len(active))
	for _, rec := range active {
		names = append(names, rec.Name)
	}
	return Refuse(CodeLimitReached, "%d of %d coding agents are at work: %s",
		len(active), max, strings.Join(names, ", "))
}

func (s *Service) newRecordIDLocked() string {
	for {
		var b [3]byte
		_, _ = rand.Read(b[:])
		id := "ca_" + hex.EncodeToString(b[:])[:4]
		if s.records[id] == nil {
			return id
		}
	}
}

func newAskID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "ask_" + hex.EncodeToString(b[:])[:8]
}

func newConversationID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	hexID := hex.EncodeToString(b[:])
	return hexID[0:8] + "-" + hexID[8:12] + "-" + hexID[12:16] + "-" + hexID[16:20] + "-" + hexID[20:32]
}

func newOMPID() string { return newConversationID() }

// expandHome expands a leading ~ against ownerHome.
func (s *Service) expandHome(path string) string {
	if path == "~" {
		return s.ownerHome
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(s.ownerHome, path[2:])
	}
	return path
}

// resolveAllowedFolder checks folder against the allowed folders after pathguard
// resolution, so a symlink cannot lead out (design Launch 1, REQ-WBA-011).
func (s *Service) resolveAllowedFolder(wb core.WorkbenchConfig, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\x00\r\n") {
		return "", Refuse(CodeFolderNotAllowed, "folder %q is not allowed", raw)
	}
	if !filepath.IsAbs(raw) && raw != "~" && !strings.HasPrefix(raw, "~/") {
		return "", Refuse(CodeFolderNotAllowed, "folder %q is not an absolute folder", raw)
	}
	full := s.expandHome(raw)
	clean := filepath.Clean(full)
	if clean == string(filepath.Separator) || (s.ownerHome != "" && clean == s.ownerHome) {
		return "", Refuse(CodeFolderNotAllowed, "folder %q is not allowed", raw)
	}
	resolved, err := pathguard.Resolve(clean)
	if err != nil {
		return "", Refuse(CodeFolderNotAllowed, "folder %q is not allowed: %v", raw, err)
	}
	st, err := os.Stat(resolved)
	if err != nil || !st.IsDir() {
		return "", Refuse(CodeFolderNotAllowed, "folder %q does not exist or is not a folder", raw)
	}
	if resolved == string(filepath.Separator) || (s.ownerHome != "" && resolved == s.ownerHome) {
		return "", Refuse(CodeFolderNotAllowed, "folder %q is not allowed", raw)
	}
	for _, allowed := range wb.Folders {
		allowedFull := s.expandHome(strings.TrimSpace(allowed))
		if allowedFull == "" {
			continue
		}
		allowedResolved, err := pathguard.Resolve(filepath.Clean(allowedFull))
		if err != nil {
			continue
		}
		if pathguard.Inside(allowedResolved, resolved) {
			return resolved, nil
		}
	}
	return "", Refuse(CodeFolderNotAllowed, "folder %q is not in the allowed folders; add it in the Workbench tab", raw)
}

// folderAllowedOnly checks that raw lies inside an allowed folder without
// requiring it to exist (resume uses it for the original repository folder).
func (s *Service) folderAllowedOnly(wb core.WorkbenchConfig, raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	resolved, err := pathguard.Resolve(filepath.Clean(s.expandHome(raw)))
	if err != nil {
		return false
	}
	for _, allowed := range wb.Folders {
		allowedResolved, err := pathguard.Resolve(filepath.Clean(s.expandHome(strings.TrimSpace(allowed))))
		if err != nil {
			continue
		}
		if pathguard.Inside(allowedResolved, resolved) {
			return true
		}
	}
	return false
}

// agentRow finds the allowed coding agent settings in the Workbench config.
func agentRow(wb core.WorkbenchConfig, id string) (core.WorkbenchAgentConfig, bool) {
	for _, row := range wb.Agents {
		if row.ID == id {
			if row.Permission == "" {
				row.Permission = core.WorkbenchPermissionDefault(id)
			}
			return row, true
		}
	}
	return core.WorkbenchAgentConfig{}, false
}

// checkAgentRow enforces the settings of one coding agent (REQ-WBA-003, 005).
func checkAgentRow(wb core.WorkbenchConfig, id string) (core.WorkbenchAgentConfig, error) {
	row, ok := agentRow(wb, id)
	if !ok {
		return core.WorkbenchAgentConfig{}, Refuse(CodeAgentNotAllowed, "coding agent %q is not allowed in the Workbench tab", id)
	}
	if !core.ValidWorkbenchAgentID(id) {
		return core.WorkbenchAgentConfig{}, Refuse(CodeAgentNotAllowed, "unknown coding agent %q", id)
	}
	if row.Permission == "" {
		row.Permission = core.WorkbenchPermissionDefault(id)
	}
	if row.Permission != "" && !core.ValidWorkbenchPermission(id, row.Permission) {
		return core.WorkbenchAgentConfig{}, Refuse(CodeAgentNotAllowed, "permission %q is not a mode of %s", row.Permission, id)
	}
	if core.WorkbenchAccountFixed(id) && row.Account != "" {
		return core.WorkbenchAgentConfig{}, Refuse(CodeAgentNotAllowed, "%s has no account to choose", id)
	}
	if core.WorkbenchPermissionNeverAsks(id, row.Permission) && wb.Answers != core.WorkbenchAnswersFullAuto {
		return core.WorkbenchAgentConfig{}, Refuse(CodeAgentNotAllowed, "permission %q of %s needs Full auto", row.Permission, id)
	}
	return row, nil
}

// ownerMessages reads the owner's messages of a chat.
func (s *Service) ownerMessages(ctx context.Context, chat string) ([]OwnerMessage, error) {
	if s.owner == nil || chat == "" {
		return nil, nil
	}
	return s.owner.OwnerMessages(ctx, chat)
}

// quoteMatchesPart reports whether quote is whole consecutive words of one
// owner message, with at least two words or the complete owner message, and at
// least 2 characters (API-WBA-003). A question answer cannot use a two-letter
// fragment such as "th".
func quoteMatchesPart(msgs []OwnerMessage, quote string) bool {
	q := normalizeSpace(quote)
	if utf8.RuneCountInString(q) < 2 {
		return false
	}
	qw := quoteWords(quote)
	if len(qw) == 0 {
		return false
	}
	for _, m := range msgs {
		if !containsWordPhrase(quoteWords(m.Text), qw...) {
			continue
		}
		if len(qw) >= 2 || strings.EqualFold(normalizeSpace(m.Text), q) {
			return true
		}
	}
	return false
}

// quoteWords splits text into lower-case words for whole-word quote checks.
func quoteWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// containsWordPhrase reports whether phrase appears as consecutive whole words
// in words.
func containsWordPhrase(words []string, phrase ...string) bool {
	if len(phrase) == 0 || len(phrase) > len(words) {
		return false
	}
	for i := 0; i+len(phrase) <= len(words); i++ {
		match := true
		for j := range phrase {
			if words[i+j] != phrase[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// quoteMatchesWholeNewer reports whether quote is the whole text of one owner
// message newer than the ask (API-WBA-003).
func quoteMatchesWholeNewer(msgs []OwnerMessage, quote string, askAt time.Time) bool {
	q := normalizeSpace(quote)
	if utf8.RuneCountInString(q) < 2 {
		return false
	}
	for _, m := range msgs {
		if normalizeSpace(m.Text) == q && m.At.After(askAt) {
			return true
		}
	}
	return false
}

// normalizeSpace makes white space equal: runs of spaces/tabs/newlines become
// one space and the ends are trimmed.
func normalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// List returns the items visible to caller (API-WBA-004).
func (s *Service) List(ctx context.Context, call Caller) (ListResult, error) {
	s.mu.Lock()
	if !call.Owner {
		if _, err := s.requireFeatureLocked(call); err != nil {
			s.mu.Unlock()
			return ListResult{}, err
		}
	}
	var records []*Record
	if call.Owner {
		for _, rec := range s.records {
			if rec.Chat == call.Chat {
				records = append(records, rec)
			}
		}
	} else {
		for _, rec := range s.records {
			if rec.LanaAgent == call.Agent {
				records = append(records, rec)
			}
		}
	}
	lanaAgent := call.Agent
	if lanaAgent == "" {
		for _, rec := range records {
			lanaAgent = rec.LanaAgent
			break
		}
	}
	wb := core.DefaultWorkbenchConfig()
	if s.config != nil && lanaAgent != "" {
		if ac, ok := s.config.Agent(lanaAgent); ok && ac.Workbench != nil {
			wb = ac.Workbench.Normalized()
		}
	}
	maxAgents := s.maxAgents(wb)
	activeCount := 0
	if lanaAgent != "" {
		activeCount = len(s.activeForAgentLocked(lanaAgent))
	} else {
		for _, rec := range records {
			if Active(rec.State) {
				activeCount++
			}
		}
	}
	items := make([]Item, 0, len(records))
	for _, rec := range records {
		items = append(items, rec.Item())
	}
	canControl := true
	if cs := s.chats[call.Chat]; cs != nil && cs.Locked {
		canControl = false
	}
	s.mu.Unlock()

	sortItems(items)
	coreState := s.coreStatus(ctx)
	return ListResult{
		Core: coreState, MaxAgents: maxAgents, Active: activeCount,
		CanControl: canControl, Items: items,
	}, nil
}

// sortItems orders needs_owner first, then active agents, then the newest
// ended (API-WBA-004).
func sortItems(items []Item) {
	rank := func(state string) int {
		switch state {
		case StateNeedsOwner:
			return 0
		case StateStarting, StateWorking, StateLanaAnswering:
			return 1
		default:
			return 2
		}
	}
	when := func(it Item) time.Time {
		if it.EndedAt != nil {
			return *it.EndedAt
		}
		return it.StartedAt
	}
	sort.SliceStable(items, func(i, j int) bool {
		ri, rj := rank(items[i].State), rank(items[j].State)
		if ri != rj {
			return ri < rj
		}
		ti, tj := when(items[i]), when(items[j])
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return items[i].ID < items[j].ID
	})
}

func (s *Service) coreStatus(ctx context.Context) string {
	if s.core == nil {
		return "stopped"
	}
	if _, err := s.core.List(ctx); err != nil {
		return "stopped"
	}
	return "running"
}

// readCheck verifies a read's access and feature gate without taking the
// observe lock.
func (s *Service) readCheck(call Caller, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !call.Owner {
		if _, err := s.requireFeatureLocked(call); err != nil {
			return err
		}
	}
	_, err := s.lookupAccessLocked(call, id)
	return err
}

// Read returns one coding agent with its assignment, open ask and answers
// (API-WBA-005). lines is the number of recent screen rows for read, default
// 20 and at most 100 (API-WBA-003).
func (s *Service) Read(ctx context.Context, call Caller, id string, lines int) (Detail, error) {
	if err := s.readCheck(call, id); err != nil {
		return Detail{}, err
	}
	if lines <= 0 {
		lines = 20
	}
	if lines > 100 {
		lines = 100
	}
	screen, _, err := s.observeRecord(ctx, id, observeOpts{autoAnswer: true, terminalLog: true})
	if err != nil {
		if errors.Is(err, ErrCoreUnavailable) {
			return Detail{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		}
		return Detail{}, Refuse(CodeWorkbenchUnavailable, "%v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.records[id]
	if rec == nil {
		return Detail{}, s.notFound(id)
	}
	detail := Detail{Item: rec.Item(), Assignment: rec.Assignment, Log: append([]AnswerEntry{}, rec.Answers...)}
	if detail.Log == nil {
		detail.Log = []AnswerEntry{}
	}
	if len(screen.Lines) > 0 {
		start := 0
		if len(screen.Lines) > lines {
			start = len(screen.Lines) - lines
		}
		detail.Messages = append([]string{}, screen.Lines[start:]...)
	}
	return detail, nil
}

// slugify makes the default branch name from a short name.
func slugify(name string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if b.Len() > 0 && !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "task"
	}
	if len(out) > 32 {
		out = strings.Trim(out[:32], "-")
		if out == "" {
			out = "task"
		}
	}
	return out
}

// validateStartInput checks the field sizes of API-WBA-003.
func validateStartInput(in StartInput) error {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return Refuse(CodeInvalidRequest, "name is required")
	}
	if utf8.RuneCountInString(name) > maxNameRunes {
		return Refuse(CodeInvalidRequest, "name must be at most %d characters", maxNameRunes)
	}
	if strings.TrimSpace(in.Assignment) == "" {
		return Refuse(CodeInvalidRequest, "assignment is required")
	}
	if len(in.Assignment) > maxAssignmentBytes {
		return Refuse(CodeInvalidRequest, "assignment must be at most 32 KiB")
	}
	if strings.ContainsAny(in.Agent, "\x00\r\n") || strings.ContainsAny(in.Branch, "\x00\r\n") {
		return Refuse(CodeInvalidRequest, "agent and branch must be one line")
	}
	return nil
}

// Start launches a coding agent in the Workbench (design Launch).
func (s *Service) Start(ctx context.Context, call Caller, in StartInput) (Result, error) {
	if err := validateStartInput(in); err != nil {
		return Result{}, err
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Branch = strings.TrimSpace(in.Branch)
	in.Assignment = cleanAgentText(in.Assignment)
	if strings.TrimSpace(in.Assignment) == "" {
		return Result{}, Refuse(CodeInvalidRequest, "assignment contains no printable text")
	}
	if err := checkAgentPaneText(strings.TrimSpace(in.Agent), in.Assignment, "assignment"); err != nil {
		s.log.Info("agentcontrol: start refused", "reason", RefusalCode(err))
		return Result{}, err
	}

	s.mu.Lock()
	if call.Owner {
		s.mu.Unlock()
		return Result{}, Refuse(CodeWorkbenchOff, "the Workbench feature is owned by the Lana agent tool")
	}
	wb, err := s.requireFeatureLocked(call)
	if err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	if err := s.checkLockedLocked(call); err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	row, err := checkAgentRow(wb, strings.TrimSpace(in.Agent))
	if err != nil {
		s.log.Info("agentcontrol: start refused", "reason", RefusalCode(err))
		s.mu.Unlock()
		return Result{}, err
	}
	resolvedFolder, err := s.resolveAllowedFolder(wb, in.Folder)
	if err != nil {
		s.log.Info("agentcontrol: start refused", "reason", RefusalCode(err))
		s.mu.Unlock()
		return Result{}, err
	}
	msgs, err := s.ownerMessages(ctx, call.Chat)
	if err != nil {
		s.mu.Unlock()
		return Result{}, err
	}

	info, repoErr := s.git.Resolve(ctx, resolvedFolder)
	isRepo := repoErr == nil
	if repoErr != nil && !errors.Is(repoErr, gitinfo.ErrNotARepo) {
		s.mu.Unlock()
		return Result{}, Refuse(CodeStartFailed, "could not read the folder in git: %v", repoErr)
	}
	inPlace := false
	if isRepo {
		if in.InPlaceQuote != "" && quoteAsksInPlace(msgs, in.InPlaceQuote) {
			inPlace = true
		}
	} else {
		if in.InPlaceQuote == "" {
			s.mu.Unlock()
			return Result{}, Refuse(CodeInPlaceRefused, "folder %q is not a git repository; working in the original folder needs the owner's words", in.Folder)
		}
		if !quoteAsksInPlace(msgs, in.InPlaceQuote) {
			s.mu.Unlock()
			return Result{}, Refuse(CodeQuoteNotFound, "%s", inPlaceQuoteRefusal)
		}
		inPlace = true
	}
	fullAuto := wb.Answers == core.WorkbenchAnswersFullAuto
	if in.FullAutoQuote != "" {
		if !quoteAsksFullAutoFor(msgs, in.FullAutoQuote, newestOwnerMessageAt(msgs)) {
			s.mu.Unlock()
			return Result{}, Refuse(CodeQuoteNotFound, "%s", fullAutoQuoteRefusal)
		}
		fullAuto = true
	}

	if inPlace {
		claim := s.claimForFolder(ctx, resolvedFolder, false)
		if other := s.overlappingRecordLocked(ctx, claim, ""); other != nil {
			err := folderBusyRefusal(other)
			s.mu.Unlock()
			return Result{}, err
		}
	}

	maxAgents := s.maxAgents(wb)
	if active := s.activeForAgentLocked(call.Agent); len(active) >= maxAgents {
		err := s.limitRefusalLocked(call.Agent, maxAgents)
		s.mu.Unlock()
		return Result{}, err
	}

	rec := &Record{
		ID: s.newRecordIDLocked(), LanaAgent: call.Agent, Chat: call.Chat,
		Agent: row.ID, Account: row.Account, Model: row.Model, Permission: row.Permission,
		Name: in.Name, Assignment: in.Assignment, Repo: resolvedFolder, Folder: resolvedFolder,
		Branch: in.Branch, Worktree: false, FullAuto: fullAuto, FullAutoQuote: in.FullAutoQuote,
		State: StateStarting, StartedAt: s.nowTime(),
	}
	s.records[rec.ID] = rec
	s.order = append(s.order, rec.ID)
	if err := s.saveLocked(); err != nil {
		s.deleteRecordLocked(rec.ID)
		s.mu.Unlock()
		return Result{}, err
	}
	s.mu.Unlock()

	s.log.Info("agentcontrol: start reserved", "id", rec.ID, "lana_agent", rec.LanaAgent, "chat", rec.Chat, "agent", rec.Agent)

	notes := []string{}
	if isRepo && !inPlace {
		branch, worktreePath, wtNotes, err := s.makeWorktree(ctx, rec.ID, resolvedFolder, in.Branch, info)
		if err != nil {
			s.cleanupStart(rec.ID)
			s.log.Info("agentcontrol: start refused", "id", rec.ID, "reason", "worktree_failed")
			return Result{}, Refuse(CodeStartFailed, "could not make a worktree: %v", err)
		}
		notes = append(notes, wtNotes...)
		workFolder := worktreePath
		repoRoot := info.Worktree
		if repoRoot == "" {
			repoRoot = info.Repo
		}
		if resolvedRoot, rerr := pathguard.Resolve(repoRoot); rerr == nil && repoRoot != "" {
			repoRoot = resolvedRoot
		}
		if repoRoot != "" {
			if rel, rerr := filepath.Rel(repoRoot, resolvedFolder); rerr == nil && rel != "." && rel != "" &&
				rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				workFolder = filepath.Join(worktreePath, rel)
				if st, serr := os.Stat(workFolder); serr != nil || !st.IsDir() {
					if mkerr := os.MkdirAll(workFolder, 0o755); mkerr != nil {
						s.cleanupStart(rec.ID)
						return Result{}, Refuse(CodeStartFailed, "could not prepare the assigned folder in the worktree: %v", mkerr)
					}
				}
			}
		}
		s.mu.Lock()
		lr := s.records[rec.ID]
		if lr == nil {
			s.mu.Unlock()
			return Result{}, s.notFound(rec.ID)
		}
		lr.Folder = workFolder
		lr.Branch = branch
		lr.Worktree = true
		lr.Repo = resolvedFolder
		saveErr := s.saveLocked()
		s.mu.Unlock()
		if saveErr != nil {
			s.cleanupStart(rec.ID)
			return Result{}, saveErr
		}
	} else {
		s.mu.Lock()
		lr := s.records[rec.ID]
		if lr == nil {
			s.mu.Unlock()
			return Result{}, s.notFound(rec.ID)
		}
		lr.Worktree = false
		lr.Repo = resolvedFolder
		lr.Folder = resolvedFolder
		if isRepo && info.Branch != "" && lr.Branch == "" {
			lr.Branch = info.Branch
		}
		saveErr := s.saveLocked()
		s.mu.Unlock()
		if saveErr != nil {
			s.cleanupStart(rec.ID)
			return Result{}, saveErr
		}
	}

	// Build the launch line and environment from the stored settings.
	s.mu.Lock()
	lr := s.records[rec.ID]
	if lr == nil {
		s.mu.Unlock()
		return Result{}, s.notFound(rec.ID)
	}
	line, convID, env, err := s.launchForLocked(lr, false)
	if err != nil {
		s.mu.Unlock()
		s.cleanupStart(rec.ID)
		return Result{}, Refuse(CodeStartFailed, "could not build the launch line: %v", err)
	}
	line = claudechat.CleanPaneText(line)
	if convID != "" && lr.ConversationID == "" {
		lr.ConversationID = convID
	}
	dir := lr.Folder
	title := lr.Name
	labels := map[string]string{
		"lana.agent":        lr.LanaAgent,
		"lana.coding_agent": lr.ID,
	}
	if lr.Agent == core.WorkbenchAgentDSH {
		labels[livechat.DshJournalLabel] = dshJournalFor(s.home, lr.ID)
	}
	if lr.Agent == core.WorkbenchAgentOMP && lr.Account != "" {
		labels[livechat.OMPProfileLabel] = lr.Account
	}
	assignment := lr.Assignment
	var sessionName, lanaAgent string
	_ = s.saveLocked()
	s.mu.Unlock()

	if err := workbench.ValidateCreateInput(line); err != nil {
		s.cleanupStart(rec.ID)
		return Result{}, Refuse(CodeStartFailed, "the launch line is not one line: %v", err)
	}
	if s.core == nil {
		s.cleanupStart(rec.ID)
		return Result{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
	}
	sess, err := s.core.Create(ctx, workbench.CreateOptions{
		Dir: dir, Env: env, Title: title, Labels: labels, Input: line,
	})
	if err != nil {
		s.cleanupStart(rec.ID)
		if errors.Is(err, ErrCoreUnavailable) {
			return Result{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		}
		return Result{}, Refuse(CodeStartFailed, "the coding agent did not start: %v", err)
	}
	s.mu.Lock()
	lr = s.records[rec.ID]
	if lr == nil {
		s.mu.Unlock()
		s.stopSession(ctx, sess.ID)
		return Result{}, s.notFound(rec.ID)
	}
	lr.WorkbenchSession = sess.ID
	if convID == "" && sess.ConversationID != "" && lr.ConversationID == "" {
		lr.ConversationID = sess.ConversationID
	}
	saveErr := s.saveLocked()
	sessionName = lr.ID
	lanaAgent = lr.LanaAgent
	s.mu.Unlock()
	if saveErr != nil {
		s.stopSession(ctx, sess.ID)
		return Result{}, saveErr
	}
	s.log.Info("agentcontrol: started session", "id", rec.ID, "lana_agent", lanaAgent, "workbench_session", sess.ID)

	last, ready, err := s.waitReady(ctx, sessionName)
	if err != nil {
		s.failRecord(ctx, sessionName, err.Error())
		if errors.Is(err, ErrCoreUnavailable) {
			return Result{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		}
		return Result{}, Refuse(CodeStartFailed, "%v", err)
	}
	if !ready {
		msg := fmt.Sprintf("no ready sign in %s: %s", s.readyTimeout, lastScreenLines(last.Lines))
		s.failRecord(ctx, sessionName, msg)
		return Result{}, Refuse(CodeStartFailed, "%s", msg)
	}
	s.mu.Lock()
	runCheck := s.records[sessionName]
	var checkAgent, checkName string
	if runCheck != nil {
		checkAgent, checkName = runCheck.Agent, runCheck.Name
	}
	s.mu.Unlock()
	if runCheck == nil {
		s.stopSession(ctx, sess.ID)
		s.failRecord(ctx, sessionName, "the record disappeared before the assignment was typed")
		return Result{}, s.notFound(sessionName)
	}
	if err := s.agentRunsError(ctx, sess.ID, checkAgent, checkName); err != nil {
		s.failRecord(ctx, sessionName, err.Error())
		if errors.Is(err, ErrCoreUnavailable) {
			return Result{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		}
		return Result{}, Refuse(CodeStartFailed, "%v", err)
	}
	if err := s.say(ctx, sess.ID, assignment); err != nil {
		s.failRecord(ctx, sessionName, err.Error())
		if errors.Is(err, ErrCoreUnavailable) {
			return Result{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		}
		return Result{}, Refuse(CodeStartFailed, "%v", err)
	}

	s.mu.Lock()
	lr = s.records[rec.ID]
	if lr == nil {
		s.mu.Unlock()
		return Result{}, s.notFound(rec.ID)
	}
	if lr.State == StateStarting {
		lr.State = StateWorking
		lr.Turn = s.newTypedTurn(assignment, last)
		lr.Now = ""
		lr.Error = ""
		lr.EndedAt = nil
	}
	if err := s.saveLocked(); err != nil {
		s.mu.Unlock()
		s.failRecord(ctx, rec.ID, "could not save the started state: "+err.Error())
		return Result{}, err
	}
	result := Result{Item: lr.Item(), Notes: notes}
	s.mu.Unlock()
	return result, nil
}

// cleanupStart removes a failed reservation and saves.
func (s *Service) cleanupStart(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.deleteRecordLocked(id)
	_ = s.saveLocked()
}

// stopSession kills one Workbench session, ignoring a missing one. A failed
// start must not leave a live coding agent behind that is no longer counted
// and cannot be stopped.
func (s *Service) stopSession(ctx context.Context, sessionID string) {
	if sessionID == "" || s.core == nil {
		return
	}
	killCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = s.core.Kill(killCtx, sessionID)
}

// failRecord marks the record Failed with an error and clears its ask, then
// stops its Workbench session (when one was created). Marking Failed first
// keeps the session.removed event from recording a misleading "session is
// gone" failure over the real start error.
func (s *Service) failRecord(ctx context.Context, id, message string) {
	s.mu.Lock()
	rec := s.records[id]
	if rec == nil {
		s.mu.Unlock()
		return
	}
	now := s.nowTime()
	rec.State = StateFailed
	rec.Error = message
	rec.EndedAt = &now
	rec.Ask = nil
	_ = s.saveLocked()
	sessionID := rec.WorkbenchSession
	s.mu.Unlock()
	s.stopSession(ctx, sessionID)
}

func (s *Service) say(ctx context.Context, sessionID, text string) error {
	if s.core == nil {
		return ErrCoreUnavailable
	}
	return s.core.Say(ctx, sessionID, claudechat.CleanPaneText(text))
}

// agentRunsError reports whether the coding agent itself still runs in the
// pane. When it died and only the shell stayed open, typing would run the text
// as a shell command.
func (s *Service) agentRunsError(ctx context.Context, sessionID, agent, name string) error {
	if s.core == nil {
		return ErrCoreUnavailable
	}
	sess, err := s.core.Get(ctx, sessionID)
	if err != nil {
		return err
	}
	expected := workbenchAgentLabel(agent)
	if sess.State == "exited" || strings.TrimSpace(sess.Agent) == "" || (expected != "" && sess.Agent != expected) {
		return Refuse(CodeWorkbenchUnavailable, "coding agent %q is not running in its pane; resume it first", name)
	}
	return nil
}

// makeWorktree creates a worktree and branch under a lock per repository. A
// defaulted branch that already exists gets a numeric suffix so two starts of
// the same name still get two worktrees and two branches (REQ-WBA-020).
func (s *Service) makeWorktree(ctx context.Context, id, repoDir, requestedBranch string, info gitinfo.Info) (string, string, []string, error) {
	lock := s.repoMutex(info.Repo)
	lock.Lock()
	defer lock.Unlock()

	explicit := strings.TrimSpace(requestedBranch) != ""
	baseBranch := strings.TrimSpace(requestedBranch)
	if baseBranch == "" {
		s.mu.Lock()
		name := ""
		if rec := s.records[id]; rec != nil {
			name = rec.Name
		}
		s.mu.Unlock()
		baseBranch = "feat/" + slugify(name)
	}
	branch := baseBranch
	var wt gitinfo.Worktree
	var err error
	for attempt := 0; attempt < 20; attempt++ {
		var path string
		path, err = s.git.SuggestPath(ctx, repoDir, branch, "")
		if err != nil {
			return "", "", nil, err
		}
		wt, err = s.git.CreateWorktree(ctx, gitinfo.CreateInput{
			Repo: repoDir, Branch: branch, NewBranch: true, Path: path,
		})
		if err == nil {
			break
		}
		if !explicit && errors.Is(err, gitinfo.ErrBranchExists) && attempt < 19 {
			branch = fmt.Sprintf("%s-%d", baseBranch, attempt+2)
			continue
		}
		return "", "", nil, err
	}
	if err != nil {
		return "", "", nil, err
	}
	var notes []string
	if out, gerr := s.git.Git(ctx, repoDir, "status", "--porcelain=v1"); gerr == nil && strings.TrimSpace(string(out)) != "" {
		notes = append(notes, "the original folder has uncommitted changes that are not in the new worktree")
	}
	return branch, wt.Path, notes, nil
}

// waitReady waits for the coding agent's input box. It answers a light ask
// through observeRecord, so a trust prompt does not block the start.
func (s *Service) waitReady(ctx context.Context, id string) (PaneScreen, bool, error) {
	deadline := time.Now().Add(s.readyTimeout)
	var last PaneScreen
	for {
		s.mu.Lock()
		rec := s.records[id]
		if rec == nil {
			s.mu.Unlock()
			return last, false, s.notFound(id)
		}
		sessionID := rec.WorkbenchSession
		state := rec.State
		s.mu.Unlock()
		if sessionID == "" || state == StateStopped || state == StateFailed {
			return last, false, nil
		}
		if s.core == nil {
			return last, false, ErrCoreUnavailable
		}
		screen, err := s.core.Screen(ctx, sessionID)
		if err != nil {
			if errors.Is(err, ErrCoreUnavailable) {
				return last, false, err
			}
			return last, false, fmt.Errorf("reading the pane: %w", err)
		}
		last = screen
		if screen.Dialog != nil {
			if _, _, oerr := s.observeRecord(ctx, id, observeOpts{autoAnswer: true, terminalLog: true}); oerr != nil && errors.Is(oerr, ErrCoreUnavailable) {
				return last, false, oerr
			}
			if time.Now().After(deadline) {
				return last, false, nil
			}
			select {
			case <-ctx.Done():
				return last, false, ctx.Err()
			case <-time.After(s.readyPoll):
			}
			continue
		}
		// Ready also needs the agent label. An empty input box alone is not
		// enough: the label comes later, and typing is refused without it.
		if screen.Ready {
			return last, true, nil
		}
		if time.Now().After(deadline) {
			return last, false, nil
		}
		select {
		case <-ctx.Done():
			return last, false, ctx.Err()
		case <-time.After(s.readyPoll):
		}
	}
}

// lastScreenLines joins the last rows of a screen that hold text, so a dialog
// above empty rows is still named in the error.
func lastScreenLines(lines []string) string {
	const keep = 6
	var parts []string
	for _, line := range lines {
		if t := strings.TrimSpace(line); t != "" {
			parts = append(parts, t)
		}
	}
	if len(parts) == 0 {
		return "the screen is empty"
	}
	if len(parts) > keep {
		parts = parts[len(parts)-keep:]
	}
	return strings.Join(parts, " | ")
}

// Send types a message into a working coding agent, or wakes a Done one after
// the limit check (REQ-WBA-012).
func (s *Service) Send(ctx context.Context, call Caller, id string, in SendInput) (Result, error) {
	if strings.TrimSpace(in.Text) == "" {
		return Result{}, Refuse(CodeInvalidRequest, "text is required")
	}
	if len(in.Text) > claudechat.MaxSayBytes {
		return Result{}, Refuse(CodeInvalidRequest, "text is too long")
	}
	text := cleanAgentText(in.Text)
	if strings.TrimSpace(text) == "" {
		return Result{}, Refuse(CodeInvalidRequest, "text contains no printable characters")
	}
	s.mu.Lock()
	if _, err := s.requireFeatureLocked(call); err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	if err := s.checkLockedLocked(call); err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	accessRec, err := s.lookupAccessLocked(call, id)
	if err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	if !call.Owner {
		if err := checkAgentPaneText(accessRec.Agent, text, "message"); err != nil {
			s.mu.Unlock()
			return Result{}, err
		}
	}
	wasDone, doneSession, doneMarker := accessRec.State == StateDone && s.core != nil, accessRec.WorkbenchSession, accessRec.DoneMarker
	s.mu.Unlock()

	before, _, err := s.observeRecord(ctx, id, observeOpts{autoAnswer: true, terminalLog: true})
	if err != nil {
		if errors.Is(err, ErrCoreUnavailable) {
			return Result{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		}
		return Result{}, Refuse(CodeWorkbenchUnavailable, "%v", err)
	}
	if wasDone {
		// observeRecord does not read the screen of a Done agent.
		if screen, serr := s.core.Screen(ctx, doneSession); serr == nil {
			before = screen
		}
		if before.TranscriptMarker == "" {
			before.TranscriptMarker = doneMarker
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.lookupAccessLocked(call, id)
	if err != nil {
		return Result{}, err
	}
	if err := s.checkLockedLocked(call); err != nil {
		return Result{}, err
	}
	if rec.Ask != nil {
		return Result{}, Refuse(CodeAskOpen, "an ask is open on coding agent %q; answer it first", rec.Name)
	}
	switch rec.State {
	case StateNeedsOwner, StateLanaAnswering:
		return Result{}, Refuse(CodeAskOpen, "an ask is open on coding agent %q; answer it first", rec.Name)
	case StateFailed, StateStopped:
		return Result{}, Refuse(CodeWorkbenchUnavailable, "coding agent %q is not running; resume it first", rec.Name)
	}
	wb, _ := s.agentWorkbenchLocked(rec.LanaAgent)
	maxAgents := s.maxAgents(wb)
	if rec.State == StateDone {
		if active := s.activeForAgentLocked(rec.LanaAgent); len(active) >= maxAgents {
			return Result{}, s.limitRefusalLocked(rec.LanaAgent, maxAgents)
		}
		if other := s.overlappingRecordLocked(ctx, s.claimForRecordLocked(ctx, rec), rec.ID); other != nil {
			return Result{}, folderBusyRefusal(other)
		}
	}
	if in.FullAutoQuote != "" {
		msgs, qerr := s.ownerMessages(ctx, call.Chat)
		if qerr != nil {
			return Result{}, qerr
		}
		requestAt := newestOwnerMessageAt(msgs)
		if rec.StartedAt.After(requestAt) {
			requestAt = rec.StartedAt
		}
		if !quoteAsksFullAutoFor(msgs, in.FullAutoQuote, requestAt) {
			return Result{}, Refuse(CodeQuoteNotFound, "%s", fullAutoQuoteRefusal)
		}
	}
	if rec.WorkbenchSession == "" {
		return Result{}, Refuse(CodeWorkbenchUnavailable, "coding agent %q has no Workbench session", rec.Name)
	}
	if err := s.agentRunsError(ctx, rec.WorkbenchSession, rec.Agent, rec.Name); err != nil {
		if errors.Is(err, ErrCoreUnavailable) {
			return Result{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		}
		return Result{}, Refuse(CodeWorkbenchUnavailable, "%v", err)
	}
	if err := s.say(ctx, rec.WorkbenchSession, text); err != nil {
		if errors.Is(err, ErrCoreUnavailable) {
			return Result{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		}
		return Result{}, Refuse(CodeWorkbenchUnavailable, "%v", err)
	}
	if in.FullAutoQuote != "" {
		rec.FullAuto = true
		rec.FullAutoQuote = in.FullAutoQuote
	}
	rec.State = StateWorking
	rec.Turn = s.newTypedTurn(text, before)
	rec.EndedAt = nil
	rec.Error = ""
	rec.Now = ""
	if err := s.saveLocked(); err != nil {
		return Result{}, err
	}
	return Result{Item: rec.Item()}, nil
}

// Stop ends a coding agent's process; a repeat returns the item (API-WBA-007).
func (s *Service) Stop(ctx context.Context, call Caller, id string) (Result, error) {
	s.mu.Lock()
	if _, err := s.requireFeatureLocked(call); err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	if err := s.checkLockedLocked(call); err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	rec, err := s.lookupAccessLocked(call, id)
	if err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	if rec.State == StateStopped || rec.State == StateFailed {
		result := Result{Item: rec.Item()}
		s.mu.Unlock()
		return result, nil
	}
	sessionID := rec.WorkbenchSession
	if sessionID != "" && s.core != nil {
		if kerr := s.core.Kill(ctx, sessionID); kerr != nil && !errors.Is(kerr, workbench.ErrNotFound) {
			s.mu.Unlock()
			if errors.Is(kerr, ErrCoreUnavailable) {
				return Result{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
			}
			return Result{}, Refuse(CodeWorkbenchUnavailable, "%v", kerr)
		}
	}
	now := s.nowTime()
	rec.State = StateStopped
	rec.EndedAt = &now
	rec.Ask = nil
	rec.Error = ""
	rec.Now = ""
	if err := s.saveLocked(); err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	result := Result{Item: rec.Item()}
	s.mu.Unlock()
	s.log.Info("agentcontrol: stopped", "id", id, "lana_agent", call.Agent)
	return result, nil
}

// Resume starts a Failed or Stopped coding agent again in the same folder and
// continues its conversation when the tool can (REQ-WBA-015, API-WBA-007).
func (s *Service) Resume(ctx context.Context, call Caller, id string) (Result, error) {
	s.mu.Lock()
	wb, err := s.requireFeatureLocked(call)
	if err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	if err := s.checkLockedLocked(call); err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	rec, err := s.lookupAccessLocked(call, id)
	if err != nil {
		s.mu.Unlock()
		return Result{}, err
	}
	if call.Owner && s.config != nil && rec.LanaAgent != "" {
		if ac, ok := s.config.Agent(rec.LanaAgent); ok && ac.Workbench != nil {
			wb = ac.Workbench.Normalized()
		}
	}
	if rec.State != StateFailed && rec.State != StateStopped {
		s.mu.Unlock()
		return Result{}, Refuse(CodeNotResumable, "coding agent %q is %s and cannot be resumed", rec.Name, rec.State)
	}
	if wb.Enabled && rec.LanaAgent != "" {
		if _, ok := agentRow(wb, rec.Agent); !ok {
			s.mu.Unlock()
			return Result{}, Refuse(CodeAgentNotAllowed, "coding agent %q is not allowed in the Workbench tab", rec.Agent)
		}
	}
	if !s.folderAllowedOnly(wb, rec.Repo) {
		s.mu.Unlock()
		return Result{}, Refuse(CodeFolderNotAllowed, "folder %q is not in the allowed folders; add it in the Workbench tab", rec.Repo)
	}
	if st, serr := os.Stat(rec.Folder); serr != nil || !st.IsDir() {
		s.mu.Unlock()
		return Result{}, Refuse(CodeFolderMissing, "the folder %q is missing", rec.Folder)
	}
	if other := s.overlappingRecordLocked(ctx, s.claimForRecordLocked(ctx, rec), rec.ID); other != nil {
		err := folderBusyRefusal(other)
		s.mu.Unlock()
		return Result{}, err
	}
	maxAgents := s.maxAgents(wb)
	if active := s.activeForAgentLocked(rec.LanaAgent); len(active) >= maxAgents {
		err := s.limitRefusalLocked(rec.LanaAgent, maxAgents)
		s.mu.Unlock()
		return Result{}, err
	}
	line, convID, env, lerr := s.launchForLocked(rec, true)
	if lerr != nil {
		s.mu.Unlock()
		return Result{}, Refuse(CodeStartFailed, "could not build the resume line: %v", lerr)
	}
	line = claudechat.CleanPaneText(line)
	dir, title := rec.Folder, rec.Name
	labels := map[string]string{"lana.agent": rec.LanaAgent, "lana.coding_agent": rec.ID}
	if rec.Agent == core.WorkbenchAgentDSH {
		labels[livechat.DshJournalLabel] = dshJournalFor(s.home, rec.ID)
	}
	if rec.Agent == core.WorkbenchAgentOMP && rec.Account != "" {
		labels[livechat.OMPProfileLabel] = rec.Account
	}
	oldSession := rec.WorkbenchSession
	// Reserve the active slot and the record before unlocking: a second
	// Resume of this record or of another record at the limit must see it.
	prev := *rec
	rec.State = StateStarting
	rec.WorkbenchSession = ""
	rec.StartedAt = s.nowTime()
	rec.EndedAt = nil
	rec.Error = ""
	rec.Now = ""
	rec.Ask = nil
	rec.Turn = nil
	if saveErr := s.saveLocked(); saveErr != nil {
		*rec = prev
		s.mu.Unlock()
		return Result{}, saveErr
	}
	s.mu.Unlock()
	restore := func() {
		s.mu.Lock()
		if cur := s.records[id]; cur != nil && cur.State == StateStarting {
			*cur = prev
			_ = s.saveLocked()
		}
		s.mu.Unlock()
	}

	if err := workbench.ValidateCreateInput(line); err != nil {
		restore()
		return Result{}, Refuse(CodeStartFailed, "the resume line is not one line: %v", err)
	}
	if oldSession != "" && s.core != nil {
		_ = s.core.Kill(ctx, oldSession)
	}
	if s.core == nil {
		restore()
		return Result{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
	}
	sess, err := s.core.Create(ctx, workbench.CreateOptions{
		Dir: dir, Env: env, Title: title, Labels: labels, Input: line,
	})
	if err != nil {
		restore()
		if errors.Is(err, ErrCoreUnavailable) {
			return Result{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		}
		return Result{}, Refuse(CodeWorkbenchUnavailable, "%v", err)
	}
	s.mu.Lock()
	rec = s.records[id]
	if rec == nil {
		s.mu.Unlock()
		s.stopSession(ctx, sess.ID)
		return Result{}, s.notFound(id)
	}
	rec.WorkbenchSession = sess.ID
	if convID != "" {
		rec.ConversationID = convID
	} else if sess.ConversationID != "" && rec.ConversationID == "" {
		rec.ConversationID = sess.ConversationID
	}
	now := s.nowTime()
	rec.State = StateStarting
	rec.StartedAt = now
	rec.EndedAt = nil
	rec.Error = ""
	rec.Now = ""
	rec.Ask = nil
	if saveErr := s.saveLocked(); saveErr != nil {
		s.mu.Unlock()
		s.stopSession(ctx, sess.ID)
		return Result{}, saveErr
	}
	s.mu.Unlock()

	last, ready, err := s.waitReady(ctx, id)
	if err != nil {
		s.failRecord(ctx, id, err.Error())
		if errors.Is(err, ErrCoreUnavailable) {
			return Result{}, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		}
		return Result{}, Refuse(CodeStartFailed, "%v", err)
	}
	if !ready {
		msg := fmt.Sprintf("no ready sign in %s: %s", s.readyTimeout, lastScreenLines(last.Lines))
		s.failRecord(ctx, id, msg)
		return Result{}, Refuse(CodeStartFailed, "%s", msg)
	}
	s.mu.Lock()
	rec = s.records[id]
	if rec == nil {
		s.mu.Unlock()
		s.stopSession(ctx, sess.ID)
		return Result{}, s.notFound(id)
	}
	if rec.State == StateStarting {
		rec.State = StateWorking
		rec.Error = ""
		rec.EndedAt = nil
	}
	if err := s.saveLocked(); err != nil {
		s.mu.Unlock()
		s.failRecord(ctx, id, "could not save the resumed state: "+err.Error())
		return Result{}, err
	}
	result := Result{Item: rec.Item()}
	s.mu.Unlock()
	return result, nil
}

// MarkDone moves an active coding agent to Done (idle and stable). The notice
// watch (T-006) calls it when a finished turn was seen.
func (s *Service) MarkDone(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.records[id]
	if rec == nil || !Active(rec.State) {
		return nil
	}
	now := s.nowTime()
	rec.State = StateDone
	rec.EndedAt = &now
	rec.Now = ""
	rec.Ask = nil
	return s.saveLocked()
}

// Reconcile compares the stored records with the Workbench core at daemon
// start (design Persistence): a session that is gone or whose program ended
// becomes Failed, ended records older than 30 days are removed, and when the
// core is not running the states stay.
func (s *Service) Reconcile(ctx context.Context) (ReconcileResult, error) {
	res := ReconcileResult{Core: "running"}
	if s.core == nil {
		res.Core = "stopped"
		s.pruneEnded(&res)
		return res, nil
	}
	sessions, err := s.core.List(ctx)
	if err != nil {
		res.Core = "stopped"
		s.pruneEnded(&res)
		return res, nil
	}
	byID := make(map[string]workbench.Session, len(sessions))
	for _, sess := range sessions {
		byID[sess.ID] = sess
	}
	var events []Event
	s.mu.Lock()
	removed := []string{}
	kept, pruned := pruneRecords(s.orderedRecordsLocked(), s.nowTime())
	if len(pruned) > 0 {
		removed = append(removed, pruned...)
		s.records = map[string]*Record{}
		s.order = s.order[:0]
		for _, rec := range kept {
			s.records[rec.ID] = rec
			s.order = append(s.order, rec.ID)
		}
	}
	now := s.nowTime()
	changed := len(removed) > 0
	for _, rec := range s.orderedRecordsLocked() {
		if !Active(rec.State) {
			continue
		}
		reason := ""
		if rec.WorkbenchSession == "" {
			reason = "the daemon stopped before the session started"
		} else if sess, ok := byID[rec.WorkbenchSession]; !ok {
			reason = "the workbench session is gone"
		} else {
			if rec.ConversationID == "" && sess.ConversationID != "" {
				rec.ConversationID = sess.ConversationID
				changed = true
			}
			if sess.State == "exited" {
				reason = stageExitedMessage(sess.ExitCode)
			} else if rec.State != StateStarting && sess.Agent == "" && sess.ResumedAgent == "" && sess.ConversationAgent == "" {
				reason = "the coding agent exited"
			}
		}
		if reason == "" {
			continue
		}
		rec.State = StateFailed
		rec.Error = reason
		rec.EndedAt = &now
		rec.Ask = nil
		res.Failed = append(res.Failed, rec.ID)
		events = append(events, Event{Kind: EventFailed, Chat: rec.Chat, AgentID: rec.ID, Name: rec.Name, State: rec.State})
		changed = true
	}
	if changed {
		if err := s.saveLocked(); err != nil {
			s.mu.Unlock()
			return res, err
		}
	}
	s.mu.Unlock()
	res.Removed = removed
	for _, ev := range events {
		s.notify(ev)
	}
	return res, nil
}

func stageExitedMessage(code int) string {
	if code != 0 {
		return fmt.Sprintf("the coding agent exited with code %d", code)
	}
	return "the coding agent exited"
}

func (s *Service) pruneEnded(res *ReconcileResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept, removed := pruneRecords(s.orderedRecordsLocked(), s.nowTime())
	if len(removed) == 0 {
		return
	}
	res.Removed = removed
	s.records = map[string]*Record{}
	s.order = s.order[:0]
	for _, rec := range kept {
		s.records[rec.ID] = rec
		s.order = append(s.order, rec.ID)
	}
	_ = s.saveLocked()
}

func (s *Service) notify(ev Event) {
	if s.opts.Notify != nil {
		s.opts.Notify(ev)
	}
}

// Close removes an ended coding agent's record at the owner's request.
func (s *Service) Close(ctx context.Context, call Caller, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.requireFeatureLocked(call); err != nil {
		return err
	}
	if err := s.checkLockedLocked(call); err != nil {
		return err
	}
	rec, err := s.lookupAccessLocked(call, id)
	if err != nil {
		return err
	}
	if Active(rec.State) {
		return Refuse(CodeInvalidRequest, "coding agent %q is still active; stop it first", rec.Name)
	}
	s.deleteRecordLocked(id)
	return s.saveLocked()
}
