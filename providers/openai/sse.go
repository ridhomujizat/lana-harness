package openai

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/id"
	"github.com/ridhomujizat/lana-harness/router"
)

type chunkDelta struct {
	Content          string `json:"content"`
	ReasoningContent string `json:"reasoning_content"`
	// Reasoning and ReasoningDetails are OpenRouter's reasoning fields.
	Reasoning        string            `json:"reasoning"`
	ReasoningDetails []reasoningDetail `json:"reasoning_details"`
	ToolCalls        []struct {
		Index    int    `json:"index"`
		ID       string `json:"id"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

// reasoningDetail is one OpenRouter reasoning_details entry. Encrypted
// entries carry no readable text.
type reasoningDetail struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Summary string `json:"summary"`
}

// thinkingText returns the reasoning text of a delta: DeepSeek's
// reasoning_content, else OpenRouter's reasoning, else the text of its
// reasoning_details. Providers that send both OpenRouter fields repeat the
// same text, so only one is read.
func (d chunkDelta) thinkingText() string {
	if d.ReasoningContent != "" {
		return d.ReasoningContent
	}
	if d.Reasoning != "" {
		return d.Reasoning
	}
	var b strings.Builder
	for _, detail := range d.ReasoningDetails {
		switch detail.Type {
		case "reasoning.text":
			b.WriteString(detail.Text)
		case "reasoning.summary":
			b.WriteString(detail.Summary)
		}
	}
	return b.String()
}

type chunkChoice struct {
	Delta        chunkDelta `json:"delta"`
	FinishReason *string    `json:"finish_reason"`
}

type chunkUsage struct {
	PromptTokens        int64 `json:"prompt_tokens"`
	CompletionTokens    int64 `json:"completion_tokens"`
	PromptCacheHitToken int64 `json:"prompt_cache_hit_tokens"`
	PromptTokensDetails struct {
		CachedTokens int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

// cachedTokens returns the cached prompt tokens from either provider shape.
func (u chunkUsage) cachedTokens() int64 {
	if u.PromptCacheHitToken > 0 {
		return u.PromptCacheHitToken
	}
	return u.PromptTokensDetails.CachedTokens
}

type chunk struct {
	Choices []chunkChoice   `json:"choices"`
	Usage   *chunkUsage     `json:"usage"`
	Error   json.RawMessage `json:"error"`
}

type toolAccumulator struct {
	id        string
	name      string
	arguments strings.Builder
}

func (a *Adapter) readSSE(ctx context.Context, body io.ReadCloser) core.ChatStream {
	return func(yield func(core.ChatEvent, error) bool) {
		defer func() { _ = body.Close() }()
		reader := newIdleReader(body, a.streamIdle)
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		acc := map[int]*toolAccumulator{}
		var finish string
		var usage *chunkUsage
		reasoning := strings.Builder{}
		sawDone := false
		eventType := ""
		for scanner.Scan() {
			if err := ctx.Err(); err != nil {
				yield(core.ChatEvent{}, err)
				return
			}
			line := strings.TrimSuffix(scanner.Text(), "\r")
			if line == "" {
				eventType = ""
				continue
			}
			if strings.HasPrefix(line, "event:") {
				eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
				continue
			}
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
			if eventType == "error" {
				yield(core.ChatEvent{}, streamError([]byte(data)))
				return
			}
			var c chunk
			if err := json.Unmarshal([]byte(data), &c); err != nil {
				yield(core.ChatEvent{}, &core.ProviderError{Class: "server", Message: "invalid response"})
				return
			}
			if errRaw := strings.TrimSpace(string(c.Error)); errRaw != "" && errRaw != "null" {
				yield(core.ChatEvent{}, streamError([]byte(errRaw)))
				return
			}
			if c.Usage != nil {
				usage = c.Usage
			}
			for _, choice := range c.Choices {
				if thinking := choice.Delta.thinkingText(); thinking != "" {
					reasoning.WriteString(thinking)
					if !yield(core.ChatEvent{Kind: core.ChatThinkingDelta, Text: thinking}, nil) {
						return
					}
				}
				if choice.Delta.Content != "" {
					if !yield(core.ChatEvent{Kind: core.ChatTextDelta, Text: choice.Delta.Content}, nil) {
						return
					}
				}
				for _, call := range choice.Delta.ToolCalls {
					entry := acc[call.Index]
					if entry == nil {
						entry = &toolAccumulator{}
						acc[call.Index] = entry
					}
					if call.ID != "" {
						entry.id = call.ID
					}
					if call.Function.Name != "" {
						entry.name = call.Function.Name
					}
					entry.arguments.WriteString(call.Function.Arguments)
				}
				if choice.FinishReason != nil && *choice.FinishReason != "" {
					finish = *choice.FinishReason
				}
			}
		}
		if err := scanner.Err(); err != nil {
			if ctx.Err() != nil {
				yield(core.ChatEvent{}, ctx.Err())
				return
			}
			yield(core.ChatEvent{}, &core.ProviderError{Class: "network", Message: err.Error()})
			return
		}
		if !sawDone && finish == "" {
			yield(core.ChatEvent{}, &core.ProviderError{Class: "network", Message: "stream disconnected before finish_reason"})
			return
		}
		if finish == "error" {
			yield(core.ChatEvent{}, &core.ProviderError{Class: "server", Message: "upstream stream finished with error"})
			return
		}
		// The accumulated reasoning becomes one thinking block, emitted before
		// the tool-use blocks so it stores first in the assistant message
		// (REQ-MDL-003).
		if reasoning.Len() > 0 {
			block := core.ContentBlock{Kind: core.BlockThinking, Text: reasoning.String()}
			if !yield(core.ChatEvent{Kind: core.ChatBlock, Block: block}, nil) {
				return
			}
		}
		indexes := make([]int, 0, len(acc))
		for index := range acc {
			indexes = append(indexes, index)
		}
		sort.Ints(indexes)
		for _, index := range indexes {
			entry := acc[index]
			callID := entry.id
			if callID == "" {
				callID = id.New()
			}
			args := entry.arguments.String()
			if args == "" {
				args = "{}"
			}
			block := core.ContentBlock{Kind: core.BlockToolUse, ID: callID, Name: entry.name, Input: json.RawMessage(args)}
			if !yield(core.ChatEvent{Kind: core.ChatBlock, Block: block}, nil) {
				return
			}
		}
		if usage != nil {
			coreUsage := core.Usage{InputTokens: usage.PromptTokens, OutputTokens: usage.CompletionTokens, CachedInputTokens: usage.cachedTokens()}
			if !yield(core.ChatEvent{Kind: core.ChatUsage, Usage: coreUsage}, nil) {
				return
			}
		}
		if finish != "" || sawDone {
			if !yield(core.ChatEvent{Kind: core.ChatStop, StopReason: mapStop(finish)}, nil) {
				return
			}
		}
	}
}

func streamError(raw []byte) *core.ProviderError {
	message := ""
	code := ""
	status := 0
	var s string
	if json.Unmarshal(raw, &s) == nil && s != "" {
		message = s
	} else {
		var obj struct {
			Message    string `json:"message"`
			Type       string `json:"type"`
			Code       string `json:"code"`
			Status     int    `json:"status"`
			StatusCode int    `json:"statusCode"`
			Error      struct {
				Message    string `json:"message"`
				Type       string `json:"type"`
				Code       string `json:"code"`
				Status     int    `json:"status"`
				StatusCode int    `json:"statusCode"`
			} `json:"error"`
		}
		if json.Unmarshal(raw, &obj) == nil {
			if obj.Error.Message != "" || obj.Error.Code != "" || obj.Error.Status != 0 || obj.Error.StatusCode != 0 {
				obj.Message = obj.Error.Message
				obj.Type = obj.Error.Type
				obj.Code = obj.Error.Code
				obj.Status = obj.Error.Status
				obj.StatusCode = obj.Error.StatusCode
			}
			message = obj.Message
			code = obj.Code
			status = obj.Status
			if status == 0 {
				status = obj.StatusCode
			}
			if message == "" {
				message = obj.Type
			}
		}
	}
	if message == "" {
		message = "upstream stream error"
	}
	if status < 400 || status > 599 {
		status = 0
	}
	class := "server"
	switch {
	case router.IsQuotaError(status, string(raw)):
		class = core.ErrorClassQuota
	case status == 401 || status == 403:
		class = "auth"
	case status == 429 || strings.Contains(strings.ToLower(message), "rate limit") || strings.Contains(strings.ToLower(message), "too many requests"):
		class = "rate_limit"
	case status == 404:
		class = core.ErrorClassNotFound
	case code == "context_length_exceeded" || isContextLengthMessage(message):
		class = "context_length"
	}
	return &core.ProviderError{Class: class, Status: status, Message: message}
}

func mapStop(reason string) string {
	switch reason {
	case "stop":
		return "end_turn"
	case "tool_calls":
		return "tool_use"
	case "length":
		return "max_tokens"
	case "":
		return "end_turn"
	default:
		return reason
	}
}

// idleReader wraps a response body so a read that stays idle longer than the
// timeout fails instead of blocking forever; the error from Read is mapped to
// a network class error by readSSE. Each Read arms a fresh timer, so any
// arriving byte resets the idle window.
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
			if r.err != nil {
				return 0, r.err
			}
			return 0, nil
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

var _ = errors.Is
var _ = fmt.Sprintf
