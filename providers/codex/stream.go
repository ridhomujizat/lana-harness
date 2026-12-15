package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/id"
)

// responsesEvent is the union of the Responses stream events this adapter
// reads (wire facts). The event type is read from the data payload, not the
// "event:" line, so both shapes work.
type responsesEvent struct {
	Type     string             `json:"type"`
	Delta    string             `json:"delta"`
	Item     *responsesItem     `json:"item"`
	Response *responsesResponse `json:"response"`
	Error    *responsesError    `json:"error"`
	Usage    *responsesUsage    `json:"usage"`
	Code     string             `json:"code"`
	Message  string             `json:"message"`
}

// responsesItem is one output item: a message, a function_call, or a
// reasoning item.
type responsesItem struct {
	Type             string             `json:"type"`
	ID               string             `json:"id"`
	CallID           string             `json:"call_id"`
	Name             string             `json:"name"`
	Arguments        string             `json:"arguments"`
	Summary          []reasoningSummary `json:"summary"`
	EncryptedContent string             `json:"encrypted_content"`
}

type reasoningSummary struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type responsesResponse struct {
	Usage  *responsesUsage `json:"usage"`
	Error  *responsesError `json:"error"`
	Status string          `json:"status"`
}

type responsesUsage struct {
	InputTokens        int64 `json:"input_tokens"`
	InputTokensDetails struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokens        int64 `json:"output_tokens"`
	OutputTokensDetails struct {
		ReasoningTokens int64 `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

type responsesError struct {
	Type     string  `json:"type"`
	Code     string  `json:"code"`
	Message  string  `json:"message"`
	PlanType string  `json:"plan_type"`
	ResetsAt float64 `json:"resets_at"`
}

// storedReasoning is the compact reasoning item kept in a thinking block's
// Signature (REQ-CDX-004, wire facts). It keeps the summary entries as they
// came.
type storedReasoning struct {
	Type             string             `json:"type"`
	ID               string             `json:"id,omitempty"`
	Summary          []reasoningSummary `json:"summary"`
	EncryptedContent string             `json:"encrypted_content,omitempty"`
}

// readSSE turns a Responses event stream into chat events. Text and reasoning
// summary deltas stream as deltas; a reasoning item and a function_call item
// become blocks when their done event arrives; usage and the stop reason
// follow response.completed (REQ-CDX-004).
func (a *Adapter) readSSE(ctx context.Context, body io.ReadCloser, secrets ...string) core.ChatStream {
	return func(yield func(core.ChatEvent, error) bool) {
		defer func() { _ = body.Close() }()
		scanner := bufio.NewScanner(newIdleReader(body, a.streamIdle))
		scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

		var reasoning strings.Builder
		hadToolCall := false
		completed := false
		sawDone := false
		stop := ""
		var usage *responsesUsage

		aborted := false
		emit := func(event core.ChatEvent) bool {
			if !yield(event, nil) {
				aborted = true
				return false
			}
			return true
		}
		fail := func(err error) {
			aborted = true
			yield(core.ChatEvent{}, err)
		}

		for scanner.Scan() {
			if err := ctx.Err(); err != nil {
				fail(err)
				return
			}
			line := strings.TrimSuffix(scanner.Text(), "\r")
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "" {
				continue
			}
			if data == "[DONE]" {
				sawDone = true
				break
			}
			var event responsesEvent
			if err := json.Unmarshal([]byte(data), &event); err != nil {
				fail(&core.ProviderError{Class: "server", Message: "invalid response event"})
				return
			}
			switch event.Type {
			case "response.output_text.delta":
				if event.Delta != "" && !emit(core.ChatEvent{Kind: core.ChatTextDelta, Text: event.Delta}) {
					return
				}
			case "response.reasoning_summary_text.delta":
				if event.Delta != "" {
					reasoning.WriteString(event.Delta)
					if !emit(core.ChatEvent{Kind: core.ChatThinkingDelta, Text: event.Delta}) {
						return
					}
				}
			case "response.output_item.done":
				if event.Item == nil {
					continue
				}
				switch event.Item.Type {
				case "function_call":
					hadToolCall = true
					if !emit(core.ChatEvent{Kind: core.ChatBlock, Block: toolUseBlock(event.Item)}) {
						return
					}
				case "reasoning":
					block := thinkingBlock(event.Item, reasoning.String())
					reasoning.Reset()
					if !emit(core.ChatEvent{Kind: core.ChatBlock, Block: block}) {
						return
					}
				}
			case "response.completed":
				completed = true
				if event.Response != nil {
					usage = event.Response.Usage
				}
				if event.Usage != nil {
					usage = event.Usage
				}
			case "response.incomplete":
				completed = true
				stop = "max_tokens"
				if event.Response != nil {
					usage = event.Response.Usage
				}
			case "response.failed", "error":
				fail(classifyStreamError(streamErrorOf(event), a.now(), secrets...))
				return
			}
		}

		if aborted {
			return
		}
		if err := scanner.Err(); err != nil {
			if ctx.Err() != nil {
				fail(ctx.Err())
				return
			}
			fail(&core.ProviderError{Class: "network", Message: err.Error()})
			return
		}
		if !completed && !sawDone {
			if ctx.Err() != nil {
				fail(ctx.Err())
				return
			}
			fail(&core.ProviderError{Class: "network", Message: "stream disconnected before response.completed"})
			return
		}
		if usage != nil {
			coreUsage := core.Usage{
				InputTokens:       usage.InputTokens,
				OutputTokens:      usage.OutputTokens,
				CachedInputTokens: usage.InputTokensDetails.CachedTokens,
			}
			if !emit(core.ChatEvent{Kind: core.ChatUsage, Usage: coreUsage}) {
				return
			}
		}
		stopReason := "end_turn"
		switch {
		case hadToolCall:
			stopReason = "tool_use"
		case stop != "":
			stopReason = stop
		}
		emit(core.ChatEvent{Kind: core.ChatStop, StopReason: stopReason})
	}
}

// toolUseBlock turns a function_call item into a tool-use block. The done
// item is the source of truth: arguments deltas are tolerated but not used.
func toolUseBlock(item *responsesItem) core.ContentBlock {
	callID := item.CallID
	if callID == "" {
		callID = item.ID
	}
	if callID == "" {
		callID = id.New()
	}
	arguments := strings.TrimSpace(item.Arguments)
	if arguments == "" || arguments == "null" {
		arguments = "{}"
	}
	return core.ContentBlock{
		Kind:  core.BlockToolUse,
		ID:    callID,
		Name:  item.Name,
		Input: json.RawMessage(arguments),
	}
}

// thinkingBlock keeps a reasoning item as a thinking block: the text is the
// joined summary, and the Signature stores the item for replay (REQ-CDX-004).
func thinkingBlock(item *responsesItem, fallback string) core.ContentBlock {
	text := reasoningText(item.Summary)
	if text == "" {
		text = fallback
	}
	summary := item.Summary
	if summary == nil {
		summary = []reasoningSummary{}
	}
	stored := storedReasoning{
		Type:             "reasoning",
		ID:               item.ID,
		Summary:          summary,
		EncryptedContent: item.EncryptedContent,
	}
	data, err := json.Marshal(stored)
	signature := reasoningPrefix
	if err == nil {
		signature += string(data)
	}
	return core.ContentBlock{Kind: core.BlockThinking, Text: text, Signature: signature}
}

// reasoningText joins the summary entries of a reasoning item.
func reasoningText(summary []reasoningSummary) string {
	var text strings.Builder
	for _, entry := range summary {
		text.WriteString(entry.Text)
	}
	return text.String()
}

// streamErr is the error of a failed stream event.
type streamErr struct {
	Code     string
	Message  string
	ResetsAt float64
}

// streamErrorOf picks the error of a response.failed or error event: the
// response's error object, else the event's own, else the top-level fields.
func streamErrorOf(event responsesEvent) streamErr {
	out := streamErr{Code: event.Code, Message: event.Message, ResetsAt: 0}
	if event.Response != nil && event.Response.Error != nil {
		out = mergeStreamError(out, event.Response.Error)
	}
	if event.Error != nil {
		out = mergeStreamError(out, event.Error)
	}
	return out
}

func mergeStreamError(out streamErr, err *responsesError) streamErr {
	if out.Code == "" {
		out.Code = firstNonEmpty(err.Code, err.Type)
	}
	if out.Message == "" {
		out.Message = err.Message
	}
	if out.ResetsAt == 0 {
		out.ResetsAt = err.ResetsAt
	}
	return out
}

// idleReader wraps a response body so a read that stays idle longer than the
// timeout fails instead of blocking forever; readSSE maps the error to a
// network class error. Each Read arms a fresh timer.
type idleReader struct {
	body    io.ReadCloser
	timeout time.Duration
	buf     []byte
	pending []byte
	err     error
}

func newIdleReader(body io.ReadCloser, timeout time.Duration) *idleReader {
	return &idleReader{body: body, timeout: timeout, buf: make([]byte, 32*1024)}
}

func (r *idleReader) Read(p []byte) (int, error) {
	if len(r.pending) > 0 {
		n := copy(p, r.pending)
		r.pending = r.pending[n:]
		return n, nil
	}
	if r.err != nil {
		return 0, r.err
	}
	type readResult struct {
		n   int
		err error
	}
	done := make(chan readResult, 1)
	go func() {
		n, err := r.body.Read(r.buf)
		done <- readResult{n: n, err: err}
	}()
	timer := time.NewTimer(r.timeout)
	defer timer.Stop()
	select {
	case res := <-done:
		if res.n > 0 {
			r.pending = r.buf[:res.n]
		}
		if res.err != nil {
			r.err = res.err
		}
		if len(r.pending) == 0 {
			return 0, r.err
		}
		n := copy(p, r.pending)
		r.pending = r.pending[n:]
		return n, nil
	case <-timer.C:
		_ = r.body.Close()
		r.err = fmt.Errorf("stream idle for %s", r.timeout)
		return 0, r.err
	}
}

func (r *idleReader) Close() error { return r.body.Close() }
