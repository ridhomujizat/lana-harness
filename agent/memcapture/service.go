// Package memcapture runs one background memory-capture pass after a turn.
package memcapture

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/agenthome"
	"github.com/ridhomujizat/lana-harness/internal/attach"
	"github.com/ridhomujizat/lana-harness/internal/llmcall"
	"github.com/ridhomujizat/lana-harness/internal/secretlike"
)

// captureTimeout bounds one pass; a pass still running at daemon shutdown is
// cancelled through the service base context (REQ-MEM-015).
const captureTimeout = 90 * time.Second

// captureMaxTokens caps the capture reply.
const captureMaxTokens = 1024

// Capture transcript bounds: keep only the latest turn with bounded tool
// outputs so a long session does not re-send its entire history and raw tool
// dumps after every turn.
const (
	captureToolOutputMaxRunes = 1500
	captureToolOutputHead     = 1000
	captureToolOutputTail     = 500
	captureTranscriptMaxRunes = 24000
	captureTranscriptHead     = 8000
	captureTranscriptTail     = 16000
)

// captureSystem is the minimal system prompt for memory capture passes.
const captureSystem = "You inspect the latest conversation turn and extract durable memory operations. Reply with only a JSON array and never call tools."

// maxOps is the most operations a reply may contribute (REQ-MEM-012).
const maxOps = 5

// maxContentRunes is the longest add/replace content (REQ-MEM-013).
const maxContentRunes = 300

// Service implements core.MemoryCapturer.
type Service struct {
	base  context.Context
	Store core.SessionStore
	LLM   core.LLMRegistry
	// LookupAgent returns the live agent config. It mirrors the compaction
	// service so both bind to the registry the same way.
	LookupAgent func(name string) (core.AgentConfig, bool)

	mu       sync.Mutex
	inFlight map[string][]core.CaptureRequest
}

// NewService creates a Service whose passes derive from base.
func NewService(base context.Context, store core.SessionStore, llm core.LLMRegistry) *Service {
	if base == nil {
		base = context.Background()
	}
	return &Service{base: base, Store: store, LLM: llm, inFlight: map[string][]core.CaptureRequest{}}
}

// Capture keeps one worker per session. Each pass reads only its own turn,
// so queue distinct follow-ups in order even when feedback arrives quickly.
func (s *Service) Capture(req core.CaptureRequest) {
	if req.SessionID == "" || req.Home == "" || s.base.Err() != nil {
		return
	}
	// Capture uses its own prompt and no tools. Avoid retaining the chat prefix.
	req.System, req.Tools = "", nil
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inFlight == nil {
		s.inFlight = map[string][]core.CaptureRequest{}
	}
	queue := s.inFlight[req.SessionID]
	for _, pending := range queue {
		if pending.TurnID == req.TurnID {
			return
		}
	}
	s.inFlight[req.SessionID] = append(queue, req)
	if len(queue) == 0 {
		go s.drain(req)
	}
}

func (s *Service) drain(req core.CaptureRequest) {
	for {
		s.run(req)
		s.mu.Lock()
		queue := s.inFlight[req.SessionID]
		if len(queue) == 1 || s.base.Err() != nil {
			delete(s.inFlight, req.SessionID)
			s.mu.Unlock()
			return
		}
		queue[0] = core.CaptureRequest{}
		s.inFlight[req.SessionID] = queue[1:]
		req = queue[1]
		s.mu.Unlock()
	}
}

// run executes one pass. Every failure is logged and dropped; it never surfaces
// as a turn error (REQ-MEM-013).
func (s *Service) run(req core.CaptureRequest) {
	ctx, cancel := context.WithTimeout(s.base, captureTimeout)
	defer cancel()

	var turnOnly []core.SessionEvent
	if reader, ok := s.Store.(core.TurnEventReader); ok && req.TurnID != "" {
		events, err := reader.TurnEvents(ctx, req.SessionID, req.TurnID)
		if err != nil {
			s.warn("read turn failed", req, err)
			return
		}
		turnOnly = events
	} else {
		events, err := s.Store.ChainEvents(ctx, req.SessionID)
		if err != nil {
			s.warn("read failed", req, err)
			return
		}
		turnOnly = latestTurnEvents(events, req.TurnID)
	}
	history, err := core.DeriveMessages(turnOnly)
	if err != nil {
		s.warn("derive failed", req, err)
		return
	}
	// REQ-ATT-007: the capture transcript shows an image as its placeholder
	// text, never as image bytes.
	history = withoutImages(history)
	if !shouldCaptureTurn(history) {
		slog.Debug("memory capture skipped: low-signal turn", "agent", req.AgentName, "session_id", req.SessionID, "turn_id", req.TurnID)
		return
	}
	transcript := formatCaptureTranscript(history)
	if strings.TrimSpace(transcript) == "" {
		return
	}
	chain, requested, ok := s.chain(req)
	if !ok {
		s.warn("provider is not registered", req, nil)
		return
	}
	// Spec 78 REQ-RPR-009: keep external CLIs out of background memory capture,
	// falling back to [router] background_model or skipping.
	chain, requested, err = llmcall.ToolBackgroundChain(s.LLM, chain, requested)
	if errors.Is(err, llmcall.ErrNoBackgroundModel) {
		llmcall.WarnNoBackground(req.AgentName, "memory_capture")
		return
	}
	if err != nil {
		s.warn("background model", req, err)
		return
	}
	userEntries, _ := agenthome.ReadEntries(agenthome.SharedUser(req.Home))
	memoryEntries, _ := agenthome.ReadEntries(agenthome.Paths(req.Home, req.AgentName).Memory)
	learn := req.CaptureSkills && reusableTurn(history)
	instruction := captureInstruction(userEntries, memoryEntries, learn)
	messages := []core.Message{
		{Role: core.RoleUser, Content: []core.ContentBlock{
			{Kind: core.BlockText, Text: "<latest-turn>\n" + transcript + "\n</latest-turn>\n\n" + instruction},
		}},
	}
	// REQ-RTR-007: the pass goes through the turn's chain, so it gets the
	// same fallback and is recorded with source memory_capture. Sending only
	// the latest turn as plain text without tool schemas keeps token usage tiny
	// even in long, tool-heavy sessions.
	stream, _, err := llmcall.Stream(ctx, s.LLM, chain, core.ChatRequest{
		System: captureSystem, Messages: messages, MaxTokens: captureMaxTokens, ReasoningEffort: "off",
	}, core.LLMCallMeta{
		Source: llmcall.SourceMemoryCapture, Agent: req.AgentName, SessionID: req.SessionID,
		TurnID: req.TurnID, Requested: requested,
	}, nil)
	if err != nil {
		s.warn("stream failed", req, err)
		return
	}
	text, usage, toolUse, err := collectReply(stream)
	if err != nil {
		s.warn("stream failed", req, err)
		return
	}
	if toolUse {
		slog.Debug("memory capture dropped: reply used a tool", "agent", req.AgentName, "session_id", req.SessionID, "turn_id", req.TurnID)
		return
	}
	ops, ok := parseOps(text)
	if !ok {
		slog.Debug("memory capture dropped: reply is not a JSON array", "agent", req.AgentName, "session_id", req.SessionID, "turn_id", req.TurnID)
		return
	}
	valid := make([]core.MemoryOp, 0, len(ops))
	for _, item := range ops {
		op := item.MemoryOp
		if op.Target == "skill" {
			if learn && op.Action == "propose" {
				s.stageSkill(req, item)
				learn = false
			}
			continue
		}
		normalized, scopeErr := normalizeOpScopeErr(op)
		if scopeErr != nil {
			reason := "scope policy rejected"
			if errors.Is(scopeErr, agenthome.ErrSecretInMemory) {
				reason = "secret content rejected"
			}
			slog.Debug("memory capture op skipped: "+reason, "agent", req.AgentName, "session_id", req.SessionID, "turn_id", req.TurnID, "target", op.Target, "action", op.Action)
			continue
		}
		op = normalized
		if !validOp(op) {
			slog.Debug("memory capture op skipped: invalid", "agent", req.AgentName, "session_id", req.SessionID, "turn_id", req.TurnID, "target", op.Target, "action", op.Action)
			continue
		}
		valid = append(valid, op)
	}
	if len(valid) > maxOps {
		valid = valid[:maxOps]
	}
	applied := make([]core.MemoryOp, 0, len(valid))
	for _, op := range valid {
		if !s.apply(req, op) {
			continue
		}
		applied = append(applied, op)
	}
	if len(applied) == 0 {
		return
	}
	payload := core.MemoryCaptured{V: core.PayloadVersion, TurnID: req.TurnID, Ops: applied, Usage: usage}
	if _, err := s.Store.Append(ctx, req.SessionID, []core.EventDraft{{Kind: core.KindMemoryCaptured, TurnID: req.TurnID, Payload: payload}}); err != nil {
		s.warn("append failed", req, err)
		return
	}
	slog.Info("memory captured", "agent", req.AgentName, "session_id", req.SessionID, "turn_id", req.TurnID, "count", len(applied),
		"input_tokens", usage.InputTokens, "output_tokens", usage.OutputTokens, "cached_input_tokens", usage.CachedInputTokens)
}

// chain returns the chain of a pass: the turn's chain when the request
// carries it, else its provider and model, else the agent's configured chain.
// ok is false when no target is known or the provider is not registered.
func (s *Service) chain(req core.CaptureRequest) ([]core.LLMTarget, string, bool) {
	if s.LLM == nil {
		return nil, "", false
	}
	if len(req.Targets) > 0 {
		requested := req.Requested
		if requested == "" {
			requested = llmcall.Address(req.Targets[0])
		}
		return req.Targets, requested, true
	}
	if req.Provider != "" && req.Model != "" {
		if _, ok := s.LLM.Provider(req.Provider); !ok {
			return nil, "", false
		}
		return []core.LLMTarget{{Provider: req.Provider, Model: req.Model}}, llmcall.Requested(req.Provider, req.Model), true
	}
	if s.LookupAgent == nil {
		return nil, "", false
	}
	cfg, ok := s.LookupAgent(req.AgentName)
	if !ok {
		return nil, "", false
	}
	chain, requested, err := llmcall.AgentChain(s.LLM, cfg)
	if err != nil {
		return nil, "", false
	}
	return chain, requested, true
}

// apply writes one validated op to its memory file. An error is logged and the
// op is skipped (REQ-MEM-013). No-op duplicate writes return false so no
// redundant capture event is recorded.
func (s *Service) apply(req core.CaptureRequest, op core.MemoryOp) bool {
	path, limit, ok := memoryTarget(req.Home, req.AgentName, op.Target)
	if !ok {
		return false
	}
	if op.Target == "user" {
		res, err := agenthome.UpdateUserMarkdown(path, op.Action, op.Content, op.OldText, limit)
		if err != nil {
			s.warn("op skipped", req, err)
			return false
		}
		return res.Changed
	}
	_, changed, err := agenthome.UpdateChanged(path, func(entries []string) ([]string, error) {
		return agenthome.Apply(entries, op.Action, op.Content, op.OldText, limit)
	})
	if err != nil {
		s.warn("op skipped", req, err)
		return false
	}
	return changed
}

// warn logs one dropped pass with the shared attribute keys.
func (s *Service) warn(message string, req core.CaptureRequest, err error) {
	slog.Warn("memory capture "+message, "agent", req.AgentName, "session_id", req.SessionID, "turn_id", req.TurnID, "error", err)
}

// memoryTarget returns the path and limit of target, using the same files and
// limits as the memory_write tool.
func memoryTarget(home, agent, target string) (string, int, bool) {
	switch target {
	case "user":
		return agenthome.SharedUser(home), agenthome.UserLimit, true
	case "memory":
		return agenthome.Paths(home, agent).Memory, agenthome.MemoryLimit, true
	}
	return "", 0, false
}

// validOp reports whether one operation passes the capture validation
// (REQ-MEM-013).
func validOp(op core.MemoryOp) bool {
	if op.Target != "user" && op.Target != "memory" {
		return false
	}
	switch op.Action {
	case "add", "replace":
		if strings.TrimSpace(op.Content) == "" || utf8.RuneCountInString(op.Content) > maxContentRunes {
			return false
		}
	case "remove":
	default:
		return false
	}
	if strings.Contains(op.Content, agenthome.Separator) || strings.Contains(op.OldText, agenthome.Separator) {
		return false
	}
	return !secretlike.Match(op.Content) && !secretlike.Match(op.OldText)
}

// collectReply reads the reply text and usage, and reports whether the reply
// held any tool-use block. A tool-use block drops the pass (REQ-MEM-013).
func collectReply(stream core.ChatStream) (string, core.Usage, bool, error) {
	var text strings.Builder
	var usage core.Usage
	toolUse := false
	for event, err := range stream {
		if err != nil {
			return "", usage, false, err
		}
		switch event.Kind {
		case core.ChatTextDelta:
			text.WriteString(event.Text)
		case core.ChatBlock:
			switch event.Block.Kind {
			case core.BlockToolUse:
				toolUse = true
			case core.BlockText:
				text.WriteString(event.Block.Text)
			}
		case core.ChatUsage:
			usage = event.Usage
		}
	}
	return text.String(), usage, toolUse, nil
}

// latestTurnEvents returns only the events belonging to turnID, falling back
// to the events from the latest turn/start onward when turnID is empty or not
// found.
func latestTurnEvents(events []core.SessionEvent, turnID string) []core.SessionEvent {
	if len(events) == 0 {
		return nil
	}
	if turnID != "" {
		out := make([]core.SessionEvent, 0, len(events))
		for _, event := range events {
			if event.TurnID == turnID {
				out = append(out, event)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	for i := len(events) - 1; i >= 0; i-- {
		if events[i].Kind == core.KindTurnStart {
			return events[i:]
		}
	}
	return events
}

// formatCaptureTranscript renders the latest turn's messages as a bounded
// plain-text transcript so memory capture never resends full session history or
// multi-kilobyte raw tool outputs.
func formatCaptureTranscript(messages []core.Message) string {
	var b strings.Builder
	toolNames := map[string]string{}
	writeLine := func(line string) {
		if line == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(line)
	}
	for _, msg := range messages {
		for _, block := range msg.Content {
			switch block.Kind {
			case core.BlockText:
				text := strings.TrimSpace(block.Text)
				if text == "" {
					continue
				}
				role := "assistant"
				if msg.Role == core.RoleUser {
					role = "owner"
				}
				writeLine(role + ": " + text)
			case core.BlockToolUse:
				toolNames[block.ID] = block.Name
				input := trimCaptureRunes(strings.TrimSpace(string(block.Input)), 300, 200, 100)
				if input != "" {
					writeLine(fmt.Sprintf("tool_call(%s): %s", block.Name, input))
				} else {
					writeLine(fmt.Sprintf("tool_call(%s)", block.Name))
				}
			case core.BlockToolResult:
				name := toolNames[block.ID]
				if name == "" {
					name = "tool"
				}
				status := "ok"
				if block.IsError {
					status = "error"
				}
				output := trimCaptureRunes(strings.TrimSpace(block.Output), captureToolOutputMaxRunes, captureToolOutputHead, captureToolOutputTail)
				writeLine(fmt.Sprintf("tool_result(%s, %s): %s", name, status, output))
			}
		}
	}
	return trimCaptureRunes(b.String(), captureTranscriptMaxRunes, captureTranscriptHead, captureTranscriptTail)
}

// trimCaptureRunes keeps head+tail runes with a middle truncation marker when s
// exceeds maxRunes.
func trimCaptureRunes(s string, maxRunes, headRunes, tailRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if headRunes+tailRunes >= len(runes) {
		return s
	}
	omitted := len(runes) - headRunes - tailRunes
	return fmt.Sprintf("%s\n...[truncated %d characters]...\n%s",
		string(runes[:headRunes]), omitted, string(runes[len(runes)-tailRunes:]))
}

// withoutImages returns a copy of messages with every image block replaced by
// its placeholder text and every tool-result image appended as a placeholder
// line, so the capture transcript carries no image bytes (REQ-ATT-007). The
// input and the stored events are not changed.
func withoutImages(messages []core.Message) []core.Message {
	out := make([]core.Message, len(messages))
	for i, message := range messages {
		blocks := make([]core.ContentBlock, len(message.Content))
		for j, block := range message.Content {
			switch block.Kind {
			case core.BlockImage:
				blocks[j] = core.ContentBlock{Kind: core.BlockText, Text: attach.Placeholder(block)}
			case core.BlockToolResult:
				if len(block.Images) > 0 {
					lines := make([]string, 0, len(block.Images))
					for _, image := range block.Images {
						lines = append(lines, attach.Placeholder(image))
					}
					extra := strings.Join(lines, "\n")
					if block.Output == "" {
						block.Output = extra
					} else {
						block.Output += "\n" + extra
					}
					block.Images = nil
				}
				blocks[j] = block
			default:
				blocks[j] = block
			}
		}
		out[i] = core.Message{Role: message.Role, Content: blocks}
	}
	return out
}

// parseOps strips a ```/```json fence and parses a JSON array of operations. It
// reports false when the reply is not a JSON array (REQ-MEM-013).
func parseOps(text string) ([]captureOp, bool) {
	trimmed := stripFence(strings.TrimSpace(text))
	if !strings.HasPrefix(trimmed, "[") {
		return nil, false
	}
	var ops []captureOp
	if err := json.Unmarshal([]byte(trimmed), &ops); err != nil {
		return nil, false
	}
	return ops, true
}

// stripFence removes one leading ```/```json fence and its closing fence.
func stripFence(text string) string {
	if !strings.HasPrefix(text, "```") {
		return text
	}
	text = strings.TrimPrefix(text, "```")
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[i+1:]
	}
	if i := strings.LastIndex(text, "```"); i >= 0 {
		text = text[:i]
	}
	return strings.TrimSpace(text)
}
