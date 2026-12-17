package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	kv "github.com/ridhomujizat/lana-harness/internal/knowledge"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
	"github.com/ridhomujizat/lana-harness/internal/secretlike"
)

// Journal-pass bounds (design §4).
const (
	journalMaxRunes    = 40000
	journalMaxNotes    = 12
	journalNoteRunes   = 500
	journalMaxTokens   = 8192
	journalCallTimeout = 120 * time.Second
)

// journalSystem is the system prompt of one journal call (design §4).
const journalSystem = `You keep a journal of what the owner and the agent did and learned. From the conversation excerpt, write short notes worth keeping for months: facts learned about people, projects, places, and topics; decisions and their reasons; plans and deadlines; documents or links the owner shared; outcomes of work. Skip greetings, chit-chat, tool mechanics, and anything temporary. Keep names, numbers, and dates. Write in the language of the conversation. Never include passwords, API keys, or tokens.
Reply with only JSON: {"notes": ["...", "..."]}, or {"notes": []} when nothing is worth keeping.
Return valid JSON: escape newlines inside strings as \n.`

// journalReply is the JSON reply of one journal call (design §4).
type journalReply struct {
	Notes []string `json:"notes"`
}

// journalOutcome is the result of one journal pass (REQ-KBG-010).
type journalOutcome int

const (
	// journalWritten means notes were appended to the vault; the mark moves.
	journalWritten journalOutcome = iota
	// journalEmpty means the model returned no notes; the mark moves.
	journalEmpty
	// journalSkipped means the pass did not run; the mark is unchanged unless
	// the session had no owner text, which moves it.
	journalSkipped
	// journalFailed means the request or parse failed; the mark stays.
	journalFailed
	// journalPreempted means the pass context was cancelled; the mark stays and
	// the pass is eligible again (REQ-KBG-031).
	journalPreempted
)

// journalFailMemory is the service's in-memory record of the most recent failed
// journal pass of one session (REQ-KBG-012).
type journalFailMemory struct {
	err      string
	at       time.Time
	failures int
}

// journalAgentFailMemory tracks exponential backoff for an agent whose provider
// is unreachable (for example a stopped local LLM server), so background and
// nightly passes do not hammer the offline provider for every unjournaled
// session of that agent.
type journalAgentFailMemory struct {
	until    time.Time
	lastAt   time.Time
	failures int
}

// journalFlight is the per-session in-flight set of journal passes. A second
// pass for a session already running is dropped; the next trigger catches up
// (design §4).
var journalFlight = struct {
	mu sync.Mutex
	m  map[string]bool
}{m: map[string]bool{}}

// journalSession appends the notes of one session to the journal of the day of
// its newest row. REQ-KNU-001–004: it reads at most journalMaxRunes of unread
// conversation text, makes one model call, and moves the journal mark. It
// reports the pass outcome (REQ-KBG-010) and, for a failed pass, the error text.
func (s *Service) journalSession(ctx context.Context, info core.SessionInfo) (outcome journalOutcome, errText string) {
	outcome = journalSkipped
	defer func() { s.recordJournalOutcome(info.ID, outcome, errText) }()

	agentCfg, ok := s.lookupAgent(info.Agent)
	if !ok || !hasKnowledgeTool(agentCfg) {
		return
	}
	if s.cfg.Journal != nil && !*s.cfg.Journal {
		return
	}
	reader, ok := s.store.(core.SessionTextReader)
	if !ok || reader == nil {
		return
	}
	if !journalBegin(info.ID) {
		return
	}
	defer journalEnd(info.ID)

	vault, idx, err := s.open()
	if err != nil {
		return s.logJournalFailure(ctx, info.ID, "knowledge journal: open failed", err)
	}
	mark, err := idx.JournalMark(info.ID)
	if err != nil {
		return s.logJournalFailure(ctx, info.ID, "knowledge journal: reading mark failed", err)
	}
	rows, err := reader.TextRows(ctx, info.ID, mark, journalMaxRunes)
	if err != nil {
		return s.logJournalFailure(ctx, info.ID, "knowledge journal: reading text failed", err)
	}
	if len(rows) == 0 {
		return journalSkipped, ""
	}
	last := rows[len(rows)-1]
	// REQ-KNU-002: text with no owner message moves the mark without a model
	// call.
	if !hasOwnerRow(rows) {
		s.setJournalMark(idx, info.ID, last.Seq)
		return journalSkipped, ""
	}

	reply, err := s.journalRequest(ctx, info, agentCfg, rows)
	if err != nil {
		outcome, errText = s.logJournalFailure(ctx, info.ID, "knowledge journal: request failed", err)
		if outcome == journalFailed && isProviderUnavailable(err) {
			s.recordJournalUnavailable(info.Agent, agentCfg)
		}
		return outcome, errText
	}
	notes, err := parseJournalNotes(reply)
	if err != nil {
		return s.logJournalFailure(ctx, info.ID, "knowledge journal: parsing reply failed", err)
	}
	notes = journalNotes(notes)
	wrote := false
	if len(notes) > 0 {
		at := time.UnixMilli(last.CreatedAt)
		block := journalBlock(info, at, notes)
		// REQ-DKN-030: a session whose agent has a domain journals into that
		// domain; every other session (for example a team) keeps the shared
		// journal.
		scope := kv.ScopeShared
		if domainAgent(s.Config, info.Agent) {
			scope = info.Agent
		}
		rel, err := vault.AppendJournalIn(scope, at.Format("2006-01-02"), block)
		if err != nil {
			return s.logJournalFailure(ctx, info.ID, "knowledge journal: appending failed", err)
		}
		if err := idx.SyncFile(filepath.Join(vault.Root(), filepath.FromSlash(rel))); err != nil {
			slog.Warn("knowledge journal: re-index failed", "path", rel, "error", err)
		}
		wrote = true
	}
	s.setJournalMark(idx, info.ID, last.Seq)
	s.clearJournalUnavailable(info.Agent, agentCfg)
	if wrote {
		return journalWritten, ""
	}
	return journalEmpty, ""
}

// logJournalFailure maps one model or storage error to an outcome and logs it:
// a preempted pass logs at debug only (REQ-KBG-031), any other failure at warn.
func (s *Service) logJournalFailure(ctx context.Context, sessionID, msg string, err error) (journalOutcome, string) {
	outcome, errText := journalFailureOutcome(ctx, err)
	if outcome == journalPreempted {
		slog.Debug("knowledge journal: preempted", "session_id", sessionID)
	} else {
		slog.Warn(msg, "session_id", sessionID, "error", err)
	}
	return outcome, errText
}

// journalFailureOutcome maps a model or storage error to journalPreempted when
// the error is a cancellation and the pass context itself is done, else to
// journalFailed with the error text (REQ-KBG-010, REQ-KBG-031).
func journalFailureOutcome(ctx context.Context, err error) (journalOutcome, string) {
	if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return journalPreempted, ""
	}
	return journalFailed, err.Error()
}

// recordJournalOutcome updates the in-memory failure memory of one session
// (REQ-KBG-012): a failure sets the error, stamps the time, and counts one more
// consecutive failure; a written or empty outcome clears it. A preempted or
// skipped outcome leaves it unchanged.
func (s *Service) recordJournalOutcome(sessionID string, outcome journalOutcome, errText string) {
	s.journalFailMu.Lock()
	defer s.journalFailMu.Unlock()
	switch outcome {
	case journalFailed:
		if s.journalFail == nil {
			s.journalFail = map[string]journalFailMemory{}
		}
		prev := s.journalFail[sessionID]
		s.journalFail[sessionID] = journalFailMemory{err: errText, at: s.now(), failures: prev.failures + 1}
	case journalWritten, journalEmpty:
		delete(s.journalFail, sessionID)
	}
}

// isProviderUnavailable reports whether err indicates the agent's provider is
// unreachable or unusable across all sessions (network down, connection
// refused, auth failure, missing secret, or exhausted quota).
func isProviderUnavailable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	var pe *core.ProviderError
	if errors.As(err, &pe) && pe != nil {
		switch pe.Class {
		case "network", "auth", "missing_secret", core.ErrorClassQuota:
			return true
		}
	}
	return false
}

// providerCredentialKey returns a stable cooldown key representing the
// primary provider and its credential configuration (kind, base URL, API key
// env, auth mode, config dir) for agentCfg, so multiple agents sharing a
// failing provider/credential back off together.
func (s *Service) providerCredentialKey(agentCfg core.AgentConfig) string {
	provider := ""
	if s.llm != nil {
		if chain, _, err := llmcall.AgentBackgroundChain(s.llm, agentCfg); err == nil && len(chain) > 0 {
			provider = chain[0].Provider
		}
	}
	if provider == "" {
		provider = agentCfg.Provider
	}
	if provider == "" {
		return ""
	}
	pCfg, ok := s.Config.Providers[provider]
	if !ok {
		return "provider:" + provider
	}
	h := sha256.New()
	h.Write([]byte(provider))
	h.Write([]byte{0})
	h.Write([]byte(pCfg.Kind))
	h.Write([]byte{0})
	h.Write([]byte(pCfg.BaseURL))
	h.Write([]byte{0})
	h.Write([]byte(pCfg.APIKeyEnv))
	h.Write([]byte{0})
	h.Write([]byte(pCfg.Auth))
	h.Write([]byte{0})
	h.Write([]byte(pCfg.ConfigDir))
	return "cred:" + provider + ":" + hex.EncodeToString(h.Sum(nil))[:16]
}

// recordJournalUnavailable advances the exponential cooldown for both agent
// and its provider/credential key.
func (s *Service) recordJournalUnavailable(agent string, agentCfg core.AgentConfig) {
	s.recordJournalAgentUnavailable(agent)
	if key := s.providerCredentialKey(agentCfg); key != "" {
		s.recordJournalProviderUnavailable(key)
	}
}

func (s *Service) recordJournalProviderUnavailable(key string) {
	if key == "" {
		return
	}
	now := s.now()
	s.journalFailMu.Lock()
	defer s.journalFailMu.Unlock()
	if s.journalProviderFail == nil {
		s.journalProviderFail = map[string]journalAgentFailMemory{}
	}
	prev := s.journalProviderFail[key]
	failures := prev.failures + 1
	shift := min(failures-1, 4)
	backoff := journalCooldown << shift
	if backoff > journalAgentMaxCooldown {
		backoff = journalAgentMaxCooldown
	}
	s.journalProviderFail[key] = journalAgentFailMemory{
		until:    now.Add(backoff),
		lastAt:   now,
		failures: failures,
	}
}

// clearJournalUnavailable clears cooldowns for both agent and its provider key.
func (s *Service) clearJournalUnavailable(agent string, agentCfg core.AgentConfig) {
	s.clearJournalAgentUnavailable(agent)
	if key := s.providerCredentialKey(agentCfg); key != "" {
		s.journalFailMu.Lock()
		delete(s.journalProviderFail, key)
		s.journalFailMu.Unlock()
	}
}

// journalCooling reports whether either the agent or its shared
// provider/credential key is currently in a cooldown window.
func (s *Service) journalCooling(agent string, agentCfg core.AgentConfig) bool {
	if s.journalAgentCooling(agent) {
		return true
	}
	key := s.providerCredentialKey(agentCfg)
	if key == "" {
		return false
	}
	now := s.now()
	s.journalFailMu.Lock()
	f, ok := s.journalProviderFail[key]
	s.journalFailMu.Unlock()
	return ok && now.Before(f.until)
}

// recordJournalAgentUnavailable advances the exponential cooldown for agent so
// remaining sessions of an offline provider are skipped until the cooldown
// expires.
func (s *Service) recordJournalAgentUnavailable(agent string) {
	if agent == "" {
		return
	}
	now := s.now()
	s.journalFailMu.Lock()
	defer s.journalFailMu.Unlock()
	if s.journalAgentFail == nil {
		s.journalAgentFail = map[string]journalAgentFailMemory{}
	}
	prev := s.journalAgentFail[agent]
	failures := prev.failures + 1
	shift := min(failures-1, 4)
	backoff := journalCooldown << shift
	if backoff > journalAgentMaxCooldown {
		backoff = journalAgentMaxCooldown
	}
	s.journalAgentFail[agent] = journalAgentFailMemory{
		until:    now.Add(backoff),
		lastAt:   now,
		failures: failures,
	}
}

// clearJournalAgentUnavailable removes any active provider-unavailable cooldown
// for agent after a successful journal pass.
func (s *Service) clearJournalAgentUnavailable(agent string) {
	if agent == "" {
		return
	}
	s.journalFailMu.Lock()
	delete(s.journalAgentFail, agent)
	s.journalFailMu.Unlock()
}

// journalAgentCooling reports whether agent is currently in a
// provider-unavailable cooldown window.
func (s *Service) journalAgentCooling(agent string) bool {
	if agent == "" {
		return false
	}
	now := s.now()
	s.journalFailMu.Lock()
	f, ok := s.journalAgentFail[agent]
	s.journalFailMu.Unlock()
	return ok && now.Before(f.until)
}

// journalAgentUnavailableSince reports whether agent recorded a
// provider-unavailable failure at or after since.
func (s *Service) journalAgentUnavailableSince(agent string, since time.Time) bool {
	if agent == "" {
		return false
	}
	s.journalFailMu.Lock()
	f, ok := s.journalAgentFail[agent]
	s.journalFailMu.Unlock()
	return ok && !f.lastAt.Before(since)
}

// journalFailureStatus returns the sessions whose most recent pass failed,
// newest first (REQ-KBG-012). The result is never nil.
func (s *Service) journalFailureStatus() []core.KnowledgeJournalFailure {
	s.journalFailMu.Lock()
	defer s.journalFailMu.Unlock()
	out := make([]core.KnowledgeJournalFailure, 0, len(s.journalFail))
	for id, f := range s.journalFail {
		out = append(out, core.KnowledgeJournalFailure{
			SessionID: id, Error: f.err, At: f.at.UnixMilli(), Failures: f.failures,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At > out[j].At })
	return out
}

// journalRequest makes the one model call of a journal pass and returns its
// raw reply (design §4).
func (s *Service) journalRequest(ctx context.Context, info core.SessionInfo, agentCfg core.AgentConfig, rows []core.TextRow) (string, error) {
	call, err := s.agentCall(info.Agent, agentCfg)
	if err != nil {
		return "", err
	}
	callCtx, cancel := context.WithTimeout(ctx, journalCallTimeout)
	defer cancel()
	stream, err := s.stream(callCtx, call, info.ID, core.ChatRequest{
		System: journalSystem,
		Messages: []core.Message{{Role: core.RoleUser, Content: []core.ContentBlock{
			{Kind: core.BlockText, Text: journalExcerpt(rows)},
		}}},
		MaxTokens:       journalMaxTokens,
		ReasoningEffort: "off",
	})
	if err != nil {
		return "", err
	}
	text, _, err := collectReply(stream)
	return text, err
}

// JournalSoon runs one journal pass for a session on the service base context,
// in a new goroutine (REQ-KNU-003a, design §4). It is the compaction observer.
// REQ-KBG-023: while a turn runs it queues the session instead of calling the
// model; the background tick picks it up, since the session stays eligible by
// its mark.
func (s *Service) JournalSoon(sessionID, agent string) {
	if s.store == nil || sessionID == "" {
		return
	}
	if s.act != nil && !s.act.quiet(s.now()) {
		return
	}
	passCtx, release := s.act.preemptible(s.base)
	go func() {
		defer release()
		info, err := s.store.Info(s.base, sessionID)
		if err != nil {
			slog.Warn("knowledge journal: session lookup failed", "session_id", sessionID, "error", err)
			return
		}
		if agent != "" {
			info.Agent = agent
		}
		s.journalSession(passCtx, info)
	}()
}

// JournalAll journals every eligible session with unread text, one at a time in
// the calling goroutine, honoring ctx cancellation. A failing session does not
// stop the rest; the errors are joined (REQ-KNU-003b, design §5).
func (s *Service) JournalAll(ctx context.Context) error {
	reader, ok := s.store.(core.SessionTextReader)
	if !ok || reader == nil {
		return nil
	}
	heads, err := reader.TextHeads(ctx)
	if err != nil {
		return err
	}
	var errs []error
	unavailableAgents := map[string]bool{}
	unavailableProviders := map[string]bool{}
	passStart := s.now()
	for _, head := range heads {
		if err := ctx.Err(); err != nil {
			errs = append(errs, err)
			break
		}
		if unavailableAgents[head.Session.Agent] {
			continue
		}
		agentCfg, hasCfg := s.lookupAgent(head.Session.Agent)
		provKey := ""
		if hasCfg {
			provKey = s.providerCredentialKey(agentCfg)
			if provKey != "" && unavailableProviders[provKey] {
				continue
			}
		}
		_, idx, err := s.open()
		if err != nil {
			errs = append(errs, err)
			continue
		}
		mark, err := idx.JournalMark(head.Session.ID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if head.MaxSeq <= mark {
			continue
		}
		outcome, _ := s.journalSession(ctx, head.Session)
		if outcome == journalFailed && s.journalAgentUnavailableSince(head.Session.Agent, passStart) {
			unavailableAgents[head.Session.Agent] = true
			if provKey != "" {
				unavailableProviders[provKey] = true
			}
		}
	}
	return errors.Join(errs...)
}

// journalExcerpt renders the rows as "seq <n> <time> <owner|agent>: <text>"
// lines (design §4).
func journalExcerpt(rows []core.TextRow) string {
	var b strings.Builder
	for i, row := range rows {
		if i > 0 {
			b.WriteByte('\n')
		}
		who := "agent"
		if row.Role == "user" {
			who = "owner"
		}
		fmt.Fprintf(&b, "seq %d %s %s: %s", row.Seq, time.UnixMilli(row.CreatedAt).Format("15:04"), who, row.Text)
	}
	return b.String()
}

// journalBlock renders the journal entry of one pass (design §4).
func journalBlock(info core.SessionInfo, at time.Time, notes []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## %s · %s · %s · session %s %q\n", at.Format("15:04"), info.Agent, info.Channel, info.ID, info.Title)
	for _, note := range notes {
		b.WriteString("- ")
		b.WriteString(note)
		b.WriteByte('\n')
	}
	return strings.TrimRight(b.String(), "\n")
}

// hasOwnerRow reports whether any row is an owner (user) message
// (REQ-KNU-002).
func hasOwnerRow(rows []core.TextRow) bool {
	for _, row := range rows {
		if row.Role == "user" {
			return true
		}
	}
	return false
}

// parseJournalNotes parses the reply as {"notes": [...]}. It tolerates a code
// fence and prose around the JSON value; an empty reply fails (REQ-KBG-004,
// design §4).
func parseJournalNotes(text string) ([]string, error) {
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("empty reply")
	}
	var reply journalReply
	if err := decodeLLMJSON(text, &reply); err != nil {
		return nil, err
	}
	return reply.Notes, nil
}

// journalNotes truncates each note to journalNoteRunes, drops empty and
// secret-like notes, and keeps at most journalMaxNotes (design §4).
func journalNotes(raw []string) []string {
	out := make([]string, 0, len(raw))
	for _, note := range raw {
		note = strings.TrimSpace(firstRunes(note, journalNoteRunes))
		if note == "" || secretlike.Match(note) {
			continue
		}
		out = append(out, note)
		if len(out) >= journalMaxNotes {
			break
		}
	}
	return out
}

// setJournalMark records the newest seq already journaled, logging but not
// failing on error.
func (s *Service) setJournalMark(idx *kv.Index, sessionID string, seq int64) {
	if err := idx.SetJournalMark(sessionID, seq); err != nil {
		slog.Warn("knowledge journal: saving mark failed", "session_id", sessionID, "error", err)
	}
}

// journalBegin claims the per-session in-flight slot, reporting false when a
// pass for the session is already running (design §4).
func journalBegin(sessionID string) bool {
	journalFlight.mu.Lock()
	defer journalFlight.mu.Unlock()
	if journalFlight.m[sessionID] {
		return false
	}
	journalFlight.m[sessionID] = true
	return true
}

// journalEnd releases the per-session in-flight slot.
func journalEnd(sessionID string) {
	journalFlight.mu.Lock()
	delete(journalFlight.m, sessionID)
	journalFlight.mu.Unlock()
}
