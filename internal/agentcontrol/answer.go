package agentcontrol

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/workbench"
	"github.com/ridhomujizat/lana-harness/internal/workbench/claudechat"
	"github.com/ridhomujizat/lana-harness/internal/workbench/livechat"
)

// AnswerInput is the answer action of the tool and the owner answer route
// (API-WBA-003, API-WBA-006).
type AnswerInput struct {
	AskID      string
	Option     string
	Text       string
	OwnerQuote string
	ToOwner    string
}

type observeOpts struct {
	autoAnswer  bool
	terminalLog bool
}

// dialogInfo is one dialog read from the screen with its computed fingerprint.
type dialogInfo struct {
	dialog      *claudechat.Dialog
	kind        string
	title       string
	body        string
	options     []AskOption
	text        string
	command     string
	toolName    string
	path        string
	workingDir  string
	fingerprint string
}

func dialogKindName(kind string) string {
	switch kind {
	case "question", "plan":
		return AskKindQuestion
	default:
		return AskKindPermission
	}
}

// dialogInfoFromScreen builds the ask shape and fingerprint of an open dialog.
func dialogInfoFromScreen(screen PaneScreen, dlg *claudechat.Dialog) dialogInfo {
	info := dialogInfo{dialog: dlg, kind: dialogKindName(dlg.Kind), title: dlg.Title}
	bodyParts := append([]string{}, dlg.Lines...)
	bodyParts = append(bodyParts, dlg.Body...)
	info.body = strings.Join(nonEmptyStrings(bodyParts), "\n")
	info.options = make([]AskOption, 0, len(dlg.Options))
	for _, opt := range dlg.Options {
		info.options = append(info.options, AskOption{Key: opt.Key, Label: opt.Label, Description: opt.Description})
	}
	textParts := []string{dlg.Title}
	textParts = append(textParts, dlg.Lines...)
	textParts = append(textParts, dlg.Body...)
	info.text = strings.Join(nonEmptyStrings(textParts), "\n")
	info.command = strings.TrimSpace(screen.Command)
	info.toolName = strings.TrimSpace(screen.ToolName)
	info.path = strings.TrimSpace(screen.Path)
	info.workingDir = strings.TrimSpace(screen.WorkingDir)
	info.fingerprint = dialogFingerprint(dlg, info.command, info.toolName, info.path, info.workingDir)
	return info
}

func isFrameRune(r rune) bool {
	if (r >= 0x2500 && r <= 0x259f) || (r >= 0x2190 && r <= 0x21ff) {
		return true
	}
	switch r {
	case '-', '_', '=', '+', '|', '~', '*':
		return true
	}
	return false
}

// isFrameOnlyRow reports whether a row draws only the dialog frame (or is
// blank), so a different pane width changing its length does not change the
// ask fingerprint.
func isFrameOnlyRow(row string) bool {
	for _, r := range row {
		if unicode.IsSpace(r) {
			continue
		}
		if !isFrameRune(r) {
			return false
		}
	}
	return true
}

// normalizeFingerprintText joins rows without white space and leaves out rows
// that only draw the frame. Any other character difference stays visible.
func normalizeFingerprintText(s string) string {
	var b strings.Builder
	for _, row := range strings.Split(s, "\n") {
		if isFrameOnlyRow(row) {
			continue
		}
		for _, r := range row {
			if unicode.IsSpace(r) {
				continue
			}
			b.WriteRune(r)
		}
	}
	return b.String()
}

func dialogFingerprint(dlg *claudechat.Dialog, command, toolName, path, workingDir string) string {
	if dlg == nil {
		return ""
	}
	h := sha256.New()
	write := func(s string) {
		_, _ = h.Write([]byte(normalizeFingerprintText(s)))
		_, _ = h.Write([]byte{0})
	}
	write(dlg.Kind)
	write(dlg.Title)
	write(strings.Join(dlg.Lines, "\n"))
	write(strings.Join(dlg.Body, "\n"))
	for _, opt := range dlg.Options {
		write(opt.Key)
		write(opt.Label)
		write(opt.Description)
	}
	write(command)
	write(toolName)
	write(path)
	write(workingDir)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// featureEnabledLocked reports whether the Lana agent's Workbench feature is
// on right now. The caller holds s.mu.
func (s *Service) featureEnabledLocked(lanaAgent string) bool {
	if s.config == nil || lanaAgent == "" {
		return false
	}
	ac, ok := s.config.Agent(lanaAgent)
	if !ok || ac.Workbench == nil {
		return false
	}
	return ac.Workbench.Normalized().Enabled
}

// thisOnceKey returns the adapter's "yes, this once" option key.
func thisOnceKey(agentID string, dlg *claudechat.Dialog) (string, bool) {
	label := workbenchAgentLabel(agentID)
	if !livechat.Supported(label) {
		return "", false
	}
	return livechat.ThisOnce(label, dlg)
}

// classifyDialog classes one open dialog with the fixed rule and the tool's
// this-once option check.
func (s *Service) classifyDialogLocked(rec *Record, info dialogInfo, screen PaneScreen) Classification {
	if !s.featureEnabledLocked(rec.LanaAgent) {
		return heavyClass("the Workbench feature is off", false)
	}
	ask := ClassifyAsk{
		Kind: info.kind, Title: info.title, Body: info.body, Lines: info.dialog.Lines,
		Options: info.options, Command: info.command, ScreenText: info.text,
		ToolName: info.toolName, Path: info.path, WorkingDir: info.workingDir, CutOff: screen.CutOff,
	}
	result := s.classifier.Detailed(ask, rec.Folder, rec.Agent)
	if info.kind == AskKindPermission && result.Class == ClassLight {
		if _, ok := thisOnceKey(rec.Agent, info.dialog); !ok {
			result = heavyClass("no this once option", false)
		}
	}
	return result
}

func (s *Service) appendAnswerLocked(rec *Record, entry AnswerEntry) {
	rec.Answers = append(rec.Answers, entry)
	if len(rec.Answers) > maxAnswers {
		rec.Answers = rec.Answers[len(rec.Answers)-maxAnswers:]
	}
}

func askPromptOpen(a *openAsk) string {
	if a == nil {
		return ""
	}
	if cmd := strings.TrimSpace(a.Command); cmd != "" {
		return cmd
	}
	if title := strings.TrimSpace(a.Title); title != "" {
		return title
	}
	if body := strings.TrimSpace(a.Body); body != "" {
		if i := strings.IndexByte(body, '\n'); i >= 0 {
			return strings.TrimSpace(body[:i])
		}
		return body
	}
	return ""
}

func optionIndexByKey(dlg *claudechat.Dialog, key string) int {
	key = strings.TrimSpace(key)
	for i, opt := range dlg.Options {
		if opt.Key == key {
			return i
		}
	}
	return -1
}

func optionLabel(dlg *claudechat.Dialog, idx int) string {
	if dlg == nil || idx < 0 || idx >= len(dlg.Options) {
		return ""
	}
	return dlg.Options[idx].Label
}

func isWriteInLabel(label string) bool {
	t := strings.ToLower(strings.TrimSpace(label))
	return strings.HasPrefix(t, "type something") ||
		strings.HasPrefix(t, "write-in") ||
		strings.HasPrefix(t, "write your own") ||
		t == "other" ||
		strings.HasPrefix(t, "other:") ||
		strings.HasPrefix(t, "other ")
}

func writeInOptionIndex(dlg *claudechat.Dialog) int {
	if dlg == nil || dlg.Kind != "question" {
		return -1
	}
	for i, opt := range dlg.Options {
		if isWriteInLabel(opt.Label) {
			return i
		}
	}
	return -1
}

func isRealWriteInField(dlg *claudechat.Dialog, optionIdx int) bool {
	if dlg == nil || dlg.Kind != "question" {
		return false
	}
	if len(dlg.Options) == 0 {
		return true
	}
	return optionIdx >= 0 && optionIdx < len(dlg.Options) && isWriteInLabel(dlg.Options[optionIdx].Label)
}

func hasOpenAgyWriteIn(agentLabel string, dlg *claudechat.Dialog) bool {
	if agentLabel != "agy" || dlg == nil || dlg.Kind != "question" {
		return false
	}
	for _, line := range dlg.Body {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "your answer:") {
			return true
		}
	}
	return false
}

var answerBreaksRE = regexp.MustCompile(` *[\n\t][ \n\t]*`)

// sanitizeAnswerText cleans typed answer text so it can never move the menu
// cursor or invoke a key binding. A write-in answer is typed as key presses,
// not pasted, so a newline or Tab would submit or leave the field; each run of
// them becomes one space.
func sanitizeAnswerText(raw string) string {
	return strings.TrimSpace(answerBreaksRE.ReplaceAllString(claudechat.CleanPaneText(raw), " "))
}

// answerSequences builds the key sequences that answer one option of a dialog,
// optionally with sanitized text in a real write-in field.
func answerSequences(agentID string, dlg *claudechat.Dialog, optionIdx int, text string) ([][]byte, error) {
	label := workbenchAgentLabel(agentID)
	if text != "" {
		text = sanitizeAnswerText(text)
		if text == "" {
			return nil, errors.New("text contains no printable characters")
		}
		if !isRealWriteInField(dlg, optionIdx) {
			return nil, errors.New("free text is allowed only in a write-in field")
		}
		if hasOpenAgyWriteIn(label, dlg) {
			return [][]byte{[]byte(text), []byte("\r")}, nil
		}
	}
	if optionIdx >= 0 && livechat.Supported(label) && livechat.HasOptionAnswers(label) {
		seqs, ok := livechat.AnswerKeys(label, dlg, optionIdx)
		if !ok || len(seqs) == 0 {
			return nil, errors.New("the tool has no answer keys for this option")
		}
		if text != "" {
			seqs = append(seqs, []byte(text), []byte("\r"))
		}
		return seqs, nil
	}
	if optionIdx < 0 {
		if text == "" || !isRealWriteInField(dlg, -1) {
			return nil, errors.New("an option or write-in field is required")
		}
		return [][]byte{[]byte(text), []byte("\r")}, nil
	}
	selected := 0
	for i, opt := range dlg.Options {
		if opt.Selected {
			selected = i
			break
		}
	}
	var seqs [][]byte
	down, up := []byte("\x1b[B"), []byte("\x1b[A")
	for selected < optionIdx {
		seqs = append(seqs, down)
		selected++
	}
	for selected > optionIdx {
		seqs = append(seqs, up)
		selected--
	}
	if text != "" {
		if label == "agy" || (dlg != nil && dlg.Multi) {
			seqs = append(seqs, []byte("\r"), []byte(text), []byte("\r"))
		} else {
			seqs = append(seqs, []byte(text), []byte("\r"))
		}
		return seqs, nil
	}
	seqs = append(seqs, []byte("\r"))
	return seqs, nil
}

// fullAutoLocked reports whether a coding agent answers heavy asks inside the
// folder: from its own quote or from the current setting (REQ-WBA-004, 045,
// 046).
func (s *Service) fullAutoLocked(rec *Record) bool {
	if rec.FullAuto {
		return true
	}
	wb, _ := s.agentWorkbenchLocked(rec.LanaAgent)
	return wb.Answers == core.WorkbenchAnswersFullAuto
}

// autoAnswerLightLocked answers a light permission ask once with "Yes, this
// once" under the Lana agent's name. It returns false when the ask is not a
// light permission request.
func (s *Service) autoAnswerLightLocked(ctx context.Context, rec *Record, dlg *claudechat.Dialog, info dialogInfo, ask *openAsk) (bool, error) {
	if ask.Kind != AskKindPermission || ask.Class != ClassLight || !s.featureEnabledLocked(rec.LanaAgent) {
		return false, nil
	}
	key, ok := thisOnceKey(rec.Agent, dlg)
	if !ok {
		return false, errors.New("no this once option")
	}
	idx := optionIndexByKey(dlg, key)
	if idx < 0 {
		return false, errors.New("no this once option")
	}
	seqs, serr := answerSequences(rec.Agent, dlg, idx, "")
	if serr != nil || len(seqs) == 0 {
		if serr == nil {
			serr = errors.New("no answer keys")
		}
		return false, serr
	}
	if s.core == nil {
		return false, ErrCoreUnavailable
	}
	if werr := s.core.WriteAnswer(ctx, rec.WorkbenchSession, workbenchAgentLabel(rec.Agent), seqs); werr != nil {
		return false, werr
	}
	prevState := rec.State
	s.appendAnswerLocked(rec, AnswerEntry{
		At: s.nowTime(), AskID: ask.AskID, By: ByRule, Who: rec.LanaAgent,
		Asked: askPromptOpen(ask), Answer: "Yes, this once", Class: ClassLight,
		Reason: ask.Reason,
	})
	rec.Ask = nil
	rec.AutoAnsweredFP = info.fingerprint
	rec.AutoAnsweredAt = s.nowTime()
	if prevState == StateStarting {
		rec.State = StateStarting
	} else {
		rec.State = StateWorking
		rec.EndedAt = nil
		rec.Now = ""
	}
	_ = s.saveLocked()
	return true, nil
}

// applyScreenLocked applies one screen reading to a record: records or clears
// the open ask, answers a light permission request once with "yes, this once",
// and reports the events for the notice layer. The caller holds s.mu.
func (s *Service) applyScreenLocked(ctx context.Context, rec *Record, screen PaneScreen, opts observeOpts) []Event {
	var events []Event
	if rec.ConversationID == "" && screen.ConversationID != "" {
		rec.ConversationID = screen.ConversationID
	}
	if screen.Stale {
		// A failed or late read has no dialog, but that proves nothing about
		// the open ask; keep it and report nothing.
		return events
	}
	if t := strings.TrimSpace(screen.Status); t != "" && Active(rec.State) {
		rec.Now = t
	}
	if screen.Dialog == nil {
		if rec.AutoAnsweredFP != "" {
			rec.AutoAnsweredFP = ""
			rec.AutoAnsweredAt = time.Time{}
		}
		if rec.Ask != nil {
			old := rec.Ask
			if opts.terminalLog {
				s.appendAnswerLocked(rec, AnswerEntry{
					At: s.nowTime(), AskID: old.AskID, By: ByTerminal, Who: "", Asked: askPromptOpen(old),
					Answer: "", Class: old.Class, Reason: old.Reason,
				})
			}
			rec.Ask = nil
			if rec.State == StateLanaAnswering || rec.State == StateNeedsOwner {
				rec.State = StateWorking
				rec.EndedAt = nil
			}
			_ = s.saveLocked()
		}
		return events
	}
	dlg := screen.Dialog
	info := dialogInfoFromScreen(screen, dlg)
	if rec.Ask != nil && rec.Ask.Fingerprint == info.fingerprint {
		if opts.autoAnswer && rec.Ask.Kind == AskKindPermission && rec.Ask.Class == ClassLight {
			if handled, err := s.autoAnswerLightLocked(ctx, rec, dlg, info, rec.Ask); handled {
				return events
			} else if err != nil {
				rec.Ask.Class = ClassHeavy
				rec.Ask.Reason = "the rule could not answer the ask: " + err.Error()
				rec.State = StateNeedsOwner
				_ = s.saveLocked()
				events = append(events, Event{Kind: EventAsk, Chat: rec.Chat, AgentID: rec.ID, Name: rec.Name, AskID: rec.Ask.AskID, Class: rec.Ask.Class, Reason: rec.Ask.Reason, State: rec.State})
			}
		}
		return events
	}
	if rec.AutoAnsweredFP == info.fingerprint {
		return events
	}

	classified := s.classifyDialogLocked(rec, info, screen)
	newAsk := &openAsk{
		Ask: Ask{
			AskID: newAskID(), Kind: info.kind, Title: info.title, Body: info.body,
			Options: info.options, Class: classified.Class, Reason: classified.Reason,
			AskedAt: s.nowTime(),
		},
		Fingerprint: info.fingerprint, Command: info.command,
		Outside: classified.Outside || screen.CutOff, CutOff: screen.CutOff,
	}

	if opts.autoAnswer && newAsk.Kind == AskKindPermission && newAsk.Class == ClassLight && s.featureEnabledLocked(rec.LanaAgent) {
		if handled, err := s.autoAnswerLightLocked(ctx, rec, dlg, info, newAsk); handled {
			return events
		} else if err != nil {
			newAsk.Class = ClassHeavy
			newAsk.Reason = "the rule could not answer the ask: " + err.Error()
			classified.Class = ClassHeavy
			classified.Reason = newAsk.Reason
		}
	}

	rec.Ask = newAsk
	var newState string
	switch {
	case !s.featureEnabledLocked(rec.LanaAgent) || newAsk.CutOff:
		newState = StateNeedsOwner
	case newAsk.Kind == AskKindQuestion:
		newState = StateLanaAnswering
	case newAsk.Class == ClassLight:
		newState = StateWorking
	case s.fullAutoLocked(rec) && !newAsk.Outside && newAsk.Kind == AskKindPermission:
		newState = StateLanaAnswering
	default:
		newState = StateNeedsOwner
	}
	rec.State = newState
	if newState == StateWorking || newState == StateLanaAnswering {
		rec.EndedAt = nil
	}
	_ = s.saveLocked()
	if newAsk.Kind != AskKindPermission || newAsk.Class != ClassLight {
		events = append(events, Event{
			Kind: EventAsk, Chat: rec.Chat, AgentID: rec.ID, Name: rec.Name,
			AskID: newAsk.AskID, Class: newAsk.Class, Reason: newAsk.Reason, State: rec.State,
		})
	}
	return events
}

// observeRecord reads the pane and applies its screen to the record.
func (s *Service) observeRecord(ctx context.Context, id string, opts observeOpts) (PaneScreen, *Ask, error) {
	var events []Event
	s.mu.Lock()
	rec := s.records[id]
	if rec == nil {
		s.mu.Unlock()
		return PaneScreen{}, nil, s.notFound(id)
	}
	if rec.WorkbenchSession == "" || !Active(rec.State) {
		ask := rec.Ask.view()
		s.mu.Unlock()
		return PaneScreen{}, ask, nil
	}
	sessionID := rec.WorkbenchSession
	if s.core == nil {
		s.mu.Unlock()
		return PaneScreen{}, nil, ErrCoreUnavailable
	}
	s.mu.Unlock()
	// Read the screen without holding the service lock.
	screen, err := s.core.Screen(ctx, sessionID)
	if err != nil {
		if errors.Is(err, workbench.ErrNotFound) {
			now := s.nowTime()
			s.mu.Lock()
			rec = s.records[id]
			if rec == nil || rec.WorkbenchSession != sessionID || !Active(rec.State) {
				ask := (*Ask)(nil)
				if rec != nil {
					ask = rec.Ask.view()
				}
				s.mu.Unlock()
				return PaneScreen{}, ask, nil
			}
			rec.State = StateFailed
			rec.Error = "the workbench session is gone"
			rec.EndedAt = &now
			rec.Ask = nil
			_ = s.saveLocked()
			events = append(events, Event{Kind: EventFailed, Chat: rec.Chat, AgentID: rec.ID, Name: rec.Name, State: rec.State})
			s.mu.Unlock()
			for _, ev := range events {
				s.notify(ev)
			}
			return PaneScreen{}, nil, nil
		}
		if errors.Is(err, ErrCoreUnavailable) {
			return PaneScreen{}, nil, err
		}
		return PaneScreen{}, nil, err
	}
	s.mu.Lock()
	rec = s.records[id]
	if rec == nil {
		s.mu.Unlock()
		return PaneScreen{}, nil, s.notFound(id)
	}
	if rec.WorkbenchSession != sessionID || !Active(rec.State) {
		ask := rec.Ask.view()
		s.mu.Unlock()
		return screen, ask, nil
	}
	events = s.applyScreenLocked(ctx, rec, screen, opts)
	ask := rec.Ask.view()
	s.mu.Unlock()
	for _, ev := range events {
		s.notify(ev)
	}
	return screen, ask, nil
}

// Observe reads the coding agent's screen, records its open ask, applies the
// light answer rule and reports to the wake hook when an ask needs a Lana
// agent or the owner. T-006's watch calls it.
func (s *Service) Observe(ctx context.Context, id string) (*Ask, error) {
	_, ask, err := s.observeRecord(ctx, id, observeOpts{autoAnswer: true, terminalLog: true})
	return ask, err
}

// Answer answers an open ask as the owner or the owning Lana agent
// (API-WBA-003 answer, API-WBA-006). The dialog is read again before typing;
// a changed or answered ask returns ask_gone and types nothing.
func (s *Service) Answer(ctx context.Context, call Caller, id string, in AnswerInput) (Result, error) {
	if strings.TrimSpace(in.AskID) == "" {
		return Result{}, Refuse(CodeInvalidRequest, "ask_id is required")
	}
	var events []Event
	var result Result
	var answerErr error
	unlocked := false
	finish := func() (Result, error) {
		if !unlocked {
			s.mu.Unlock()
			unlocked = true
		}
		for _, ev := range events {
			s.notify(ev)
		}
		return result, answerErr
	}

	s.mu.Lock()
	if _, err := s.requireFeatureLocked(call); err != nil {
		answerErr = err
		return finish()
	}
	if err := s.checkLockedLocked(call); err != nil {
		answerErr = err
		return finish()
	}
	rec, err := s.lookupAccessLocked(call, id)
	if err != nil {
		answerErr = err
		return finish()
	}
	if rec.Ask == nil || rec.Ask.AskID != in.AskID {
		answerErr = Refuse(CodeAskGone, "the ask changed or is already answered; nothing was typed")
		return finish()
	}
	ask := rec.Ask
	quote := strings.TrimSpace(in.OwnerQuote)
	by, who := ByAgent, rec.LanaAgent
	loggedClass, loggedReason := ask.Class, ask.Reason

	if call.Owner {
		by = ByOwner
		who = ""
		quote = ""
	} else {
		if strings.TrimSpace(in.ToOwner) != "" {
			// Escalating to the owner types nothing; the list updates and the
			// chat is told once.
			ok, synced, syncErr := s.recheckAskLocked(ctx, rec, ask)
			events = append(events, synced...)
			if syncErr != nil {
				answerErr = syncErr
				return finish()
			}
			if !ok {
				answerErr = Refuse(CodeAskGone, "the ask changed or is already answered; nothing was typed")
				return finish()
			}
			ask.Class = ClassHeavy
			rec.State = StateNeedsOwner
			if err := s.saveLocked(); err != nil {
				answerErr = err
				return finish()
			}
			events = append(events, Event{Kind: EventAsk, Chat: rec.Chat, AgentID: rec.ID, Name: rec.Name, AskID: ask.AskID, Class: ask.Class, Reason: ask.Reason, State: rec.State})
			result = Result{Item: rec.Item()}
			return finish()
		}
		switch {
		case ask.CutOff:
			if quote == "" {
				answerErr = Refuse(CodeAskIsHeavy, "this ask is heavy; it belongs to the owner")
				return finish()
			}
			msgs, qerr := s.ownerMessages(ctx, rec.Chat)
			if qerr != nil {
				answerErr = qerr
				return finish()
			}
			if !quoteMatchesWholeNewer(msgs, quote, ask.AskedAt) {
				answerErr = Refuse(CodeQuoteNotFound, "the quoted words are not the whole of an owner message newer than the ask")
				return finish()
			}
			loggedClass = ClassHeavy
			loggedReason = ask.Reason
		case ask.Kind == AskKindQuestion:
			msgs, qerr := s.ownerMessages(ctx, rec.Chat)
			if qerr != nil {
				answerErr = qerr
				return finish()
			}
			if quote == "" {
				answerErr = Refuse(CodeAskIsHeavy, "a question needs the owner's own words; answer it with owner_quote or send it to the owner")
				return finish()
			}
			if !quoteMatchesPart(msgs, quote) {
				answerErr = Refuse(CodeQuoteNotFound, "the quoted words are in no owner message of this chat")
				return finish()
			}
			loggedClass = ClassLight
			loggedReason = "owner words"
		case ask.Kind == AskKindPermission:
			if ask.Class == ClassLight {
				loggedClass = ClassLight
				loggedReason = ask.Reason
			} else if s.fullAutoLocked(rec) && !ask.Outside {
				loggedClass = ClassHeavy
				loggedReason = ask.Reason
			} else {
				if quote == "" {
					answerErr = Refuse(CodeAskIsHeavy, "this ask is heavy; it belongs to the owner")
					return finish()
				}
				msgs, qerr := s.ownerMessages(ctx, rec.Chat)
				if qerr != nil {
					answerErr = qerr
					return finish()
				}
				if !quoteMatchesWholeNewer(msgs, quote, ask.AskedAt) {
					answerErr = Refuse(CodeQuoteNotFound, "the quoted words are not the whole of an owner message newer than the ask")
					return finish()
				}
				loggedClass = ClassHeavy
				loggedReason = ask.Reason
			}
		default:
			if quote == "" {
				answerErr = Refuse(CodeAskIsHeavy, "this ask is heavy; it belongs to the owner")
				return finish()
			}
			msgs, qerr := s.ownerMessages(ctx, rec.Chat)
			if qerr != nil {
				answerErr = qerr
				return finish()
			}
			if !quoteMatchesWholeNewer(msgs, quote, ask.AskedAt) {
				answerErr = Refuse(CodeQuoteNotFound, "the quoted words are not the whole of an owner message newer than the ask")
				return finish()
			}
		}
	}

	optionText := strings.TrimSpace(in.Option)
	hasRawText := in.Text != ""
	text := sanitizeAnswerText(in.Text)
	if hasRawText && text == "" {
		answerErr = Refuse(CodeInvalidRequest, "text contains no printable characters")
		return finish()
	}
	if !call.Owner && text != "" {
		if err := checkAgentPaneText(rec.Agent, text, "answer"); err != nil {
			answerErr = err
			return finish()
		}
	}
	if !call.Owner && ask.Kind == AskKindPermission {
		if hasRawText || text != "" {
			answerErr = Refuse(CodeInvalidRequest, "free text is not allowed for a permission ask")
			return finish()
		}
		if optionText == "" {
			answerErr = Refuse(CodeInvalidRequest, "the Lana agent must choose a known this-once option in a permission ask")
			return finish()
		}
	}
	if optionText == "" && text == "" {
		answerErr = Refuse(CodeInvalidRequest, "option or text is required")
		return finish()
	}

	// Re-read the dialog and compare its fingerprint with ask_id before typing.
	if s.core == nil {
		answerErr = Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		return finish()
	}
	sessionID := rec.WorkbenchSession
	s.mu.Unlock()
	unlocked = true
	screen, serr := s.core.Screen(ctx, sessionID)
	s.mu.Lock()
	unlocked = false
	if _, err := s.requireFeatureLocked(call); err != nil {
		answerErr = err
		return finish()
	}
	if err := s.checkLockedLocked(call); err != nil {
		answerErr = err
		return finish()
	}
	rec, err = s.lookupAccessLocked(call, id)
	if err != nil {
		answerErr = err
		return finish()
	}
	if rec.Ask == nil || rec.Ask.AskID != in.AskID {
		answerErr = Refuse(CodeAskGone, "the ask changed or is already answered; nothing was typed")
		return finish()
	}
	ask = rec.Ask
	if serr != nil {
		if errors.Is(serr, ErrCoreUnavailable) {
			answerErr = Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		} else {
			answerErr = Refuse(CodeWorkbenchUnavailable, "%v", serr)
		}
		return finish()
	}
	currentFP := ""
	if screen.Dialog != nil {
		currentFP = dialogInfoFromScreen(screen, screen.Dialog).fingerprint
	}
	if screen.Dialog == nil || currentFP != ask.Fingerprint {
		events = append(events, s.applyScreenLocked(ctx, rec, screen, observeOpts{})...)
		answerErr = Refuse(CodeAskGone, "the ask changed or is already answered; nothing was typed")
		return finish()
	}
	dlg := screen.Dialog

	var idx int
	typedText := ""
	answerText := ""
	if optionText != "" {
		idx = optionIndexByKey(dlg, optionText)
		if idx < 0 {
			answerErr = Refuse(CodeInvalidRequest, "option %q is not an option of this ask", optionText)
			return finish()
		}
		label := optionLabel(dlg, idx)
		answerText = label
		if text != "" {
			if !isRealWriteInField(dlg, idx) {
				answerErr = Refuse(CodeInvalidRequest, "free text is allowed only in a write-in field")
				return finish()
			}
			typedText = text
			answerText = label + ": " + text
		}
	} else {
		idx = writeInOptionIndex(dlg)
		if !isRealWriteInField(dlg, idx) {
			answerErr = Refuse(CodeInvalidRequest, "free text is allowed only in a write-in field")
			return finish()
		}
		typedText = text
		answerText = text
	}
	if !call.Owner {
		label := optionLabel(dlg, idx)
		if standingOptionLabel(label) {
			answerErr = Refuse(CodeInvalidRequest, "the Lana agent may not choose the standing option %q", label)
			return finish()
		}
		if ask.Kind == AskKindPermission {
			key, ok := thisOnceKey(rec.Agent, dlg)
			if !ok || optionText == "" || key != optionText {
				answerErr = Refuse(CodeInvalidRequest, "the Lana agent may only choose a known this-once option in a permission ask")
				return finish()
			}
		}
	}
	seqs, seqErr := answerSequences(rec.Agent, dlg, idx, typedText)
	if seqErr != nil {
		answerErr = Refuse(CodeInvalidRequest, "%v", seqErr)
		return finish()
	}
	if werr := s.core.WriteAnswer(ctx, rec.WorkbenchSession, workbenchAgentLabel(rec.Agent), seqs); werr != nil {
		if errors.Is(werr, ErrCoreUnavailable) {
			answerErr = Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		} else {
			answerErr = Refuse(CodeWorkbenchUnavailable, "%v", werr)
		}
		return finish()
	}
	s.appendAnswerLocked(rec, AnswerEntry{
		At: s.nowTime(), AskID: ask.AskID, By: by, Who: who, Asked: askPromptOpen(ask),
		Answer: answerText, Class: loggedClass, Reason: loggedReason, Quote: quote,
	})
	rec.Ask = nil
	rec.AutoAnsweredFP = ask.Fingerprint
	rec.AutoAnsweredAt = s.nowTime()
	rec.State = StateWorking
	rec.EndedAt = nil
	rec.Now = ""
	if err := s.saveLocked(); err != nil {
		answerErr = err
		return finish()
	}
	result = Result{Item: rec.Item()}
	return finish()
}

// standingOptionLabel reports a dialog option that allows an action for the
// session, project or forever, or changes the permission mode. The Lana agent
// must never choose one of these itself.
func standingOptionLabel(label string) bool {
	lower := strings.ToLower(strings.TrimSpace(label))
	for _, s := range []string{
		"don't ask again", "dont ask again", "never ask", "always allow", "allow all",
		"allow for all", "yes to all", "this session", "for this project",
		"for this workspace", "for the rest of", "switch to", "auto mode",
		"auto-accept", "accept edits", "accept-edits", "persist", "globally",
	} {
		if strings.Contains(lower, s) {
			return true
		}
	}
	return false
}

// recheckAskLocked returns whether the ask is still on screen, recording a
// replacement without answering it when it changed. The caller holds s.mu; the
// screen read itself runs without the service lock.
func (s *Service) recheckAskLocked(ctx context.Context, rec *Record, ask *openAsk) (bool, []Event, error) {
	if s.core == nil {
		return false, nil, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
	}
	sessionID := rec.WorkbenchSession
	s.mu.Unlock()
	screen, err := s.core.Screen(ctx, sessionID)
	s.mu.Lock()
	if s.records[rec.ID] != rec || rec.Ask != ask {
		return false, nil, nil
	}
	if err != nil {
		if errors.Is(err, ErrCoreUnavailable) {
			return false, nil, Refuse(CodeWorkbenchUnavailable, "the workbench core is not running")
		}
		return false, nil, Refuse(CodeWorkbenchUnavailable, "%v", err)
	}
	fp := ""
	if screen.Dialog != nil {
		fp = dialogInfoFromScreen(screen, screen.Dialog).fingerprint
	}
	if screen.Dialog != nil && fp == ask.Fingerprint {
		return true, nil, nil
	}
	events := s.applyScreenLocked(ctx, rec, screen, observeOpts{})
	return false, events, nil
}
