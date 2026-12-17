package codex

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/ridhomujizat/lana-harness/core"
	"github.com/ridhomujizat/lana-harness/internal/models"
)

// reasoningPrefix marks a thinking block whose Signature holds a Codex
// reasoning item (REQ-CDX-004, wire facts).
const reasoningPrefix = "codex_reasoning:"

// ErrUnsupported is returned for content that cannot be mapped to the
// Responses API.
var ErrUnsupported = errors.New("unsupported")

type wireRequest struct {
	Model             string         `json:"model"`
	Instructions      string         `json:"instructions,omitempty"`
	Input             []any          `json:"input"`
	Tools             []wireTool     `json:"tools,omitempty"`
	ToolChoice        string         `json:"tool_choice"`
	ParallelToolCalls bool           `json:"parallel_tool_calls"`
	Store             bool           `json:"store"`
	Stream            bool           `json:"stream"`
	Include           []string       `json:"include"`
	PromptCacheKey    string         `json:"prompt_cache_key,omitempty"`
	MaxOutputTokens   int            `json:"max_output_tokens,omitempty"`
	Reasoning         *wireReasoning `json:"reasoning,omitempty"`
}

type wireTool struct {
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
	Strict      bool            `json:"strict"`
}

type wireReasoning struct {
	Effort  string `json:"effort"`
	Summary string `json:"summary"`
}

// buildRequestBody maps a core request to a streamed Responses request
// (REQ-CDX-004). It never sends temperature or top_p: the backend rejects
// them (wire facts).
func buildRequestBody(req core.ChatRequest) ([]byte, error) {
	input, err := buildInput(req.Messages)
	if err != nil {
		return nil, err
	}
	out := wireRequest{
		Model:             req.Model,
		Instructions:      req.System,
		Input:             input,
		ToolChoice:        "auto",
		ParallelToolCalls: true,
		Store:             false,
		Stream:            true,
		Include:           []string{"reasoning.encrypted_content"},
		PromptCacheKey:    codexPromptCacheKey(req),
		MaxOutputTokens:   req.MaxTokens,
	}
	for _, spec := range req.Tools {
		parameters := spec.InputSchema
		if len(parameters) == 0 || !json.Valid(parameters) {
			parameters = json.RawMessage(`{"type":"object"}`)
		}
		out.Tools = append(out.Tools, wireTool{
			Type:        "function",
			Name:        spec.Name,
			Description: spec.Description,
			Parameters:  parameters,
			Strict:      false,
		})
	}
	if effort := codexEffort(req.Model, req.ReasoningEffort); effort != "" {
		out.Reasoning = &wireReasoning{Effort: effort, Summary: "auto"}
	}
	return json.Marshal(out)
}

// codexPromptCacheKey computes a stable cache routing key from the model and
// head system prompt (excluding mutable mid-session tool additions) so turns
// stay pinned to the same provider cache shard even after deferred tools load.
func codexPromptCacheKey(req core.ChatRequest) string {
	if req.System == "" {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(req.Model))
	h.Write([]byte{0})
	h.Write([]byte(req.System))
	return "lana:" + hex.EncodeToString(h.Sum(nil))[:32]
}

// buildInput maps lana messages to Responses input items (REQ-CDX-004).
func buildInput(messages []core.Message) ([]any, error) {
	out := make([]any, 0, len(messages))
	for _, message := range messages {
		switch message.Role {
		case core.RoleUser:
			out = appendUserInput(out, message.Content)
		case core.RoleAssistant:
			var err error
			out, err = appendAssistantInput(out, message.Content)
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("unknown role: %s", message.Role)
		}
	}
	return out, nil
}

// appendUserInput maps a user message: text and images become one user
// message, each tool result becomes a function_call_output item, and images
// inside a tool result follow it as a user message (REQ-CDX-004).
func appendUserInput(out []any, blocks []core.ContentBlock) []any {
	parts := make([]any, 0, len(blocks))
	flush := func() {
		if len(parts) == 0 {
			return
		}
		out = append(out, userMessage(parts))
		parts = make([]any, 0, len(blocks))
	}
	for _, block := range blocks {
		switch block.Kind {
		case core.BlockText:
			if block.Text != "" {
				parts = append(parts, inputText(block.Text))
			}
		case core.BlockImage:
			if part, ok := inputImage(block); ok {
				parts = append(parts, part)
			}
		case core.BlockToolResult:
			flush()
			out = append(out, functionCallOutput(block))
			if images := toolResultImages(block); len(images) > 0 {
				out = append(out, userMessage(images))
			}
		}
	}
	flush()
	return out
}

// appendAssistantInput maps an assistant message. A thinking block whose
// Signature starts with reasoningPrefix is replayed as the stored reasoning
// item; any other thinking block is dropped (REQ-CDX-004).
func appendAssistantInput(out []any, blocks []core.ContentBlock) ([]any, error) {
	parts := make([]any, 0, len(blocks))
	flush := func() {
		if len(parts) == 0 {
			return
		}
		out = append(out, assistantMessage(parts))
		parts = make([]any, 0, len(blocks))
	}
	for _, block := range blocks {
		switch block.Kind {
		case core.BlockThinking:
			if replay, ok := reasoningReplay(block.Signature); ok {
				flush()
				out = append(out, replay)
			}
		case core.BlockText:
			if block.Text != "" {
				parts = append(parts, outputText(block.Text))
			}
		case core.BlockToolUse:
			flush()
			out = append(out, functionCall(block))
		case core.BlockImage:
			return nil, ErrUnsupported
		}
	}
	flush()
	return out, nil
}

func userMessage(parts []any) map[string]any {
	return map[string]any{"type": "message", "role": "user", "content": parts}
}

func assistantMessage(parts []any) map[string]any {
	return map[string]any{"type": "message", "role": "assistant", "content": parts}
}

func inputText(text string) map[string]any {
	return map[string]any{"type": "input_text", "text": text}
}

func outputText(text string) map[string]any {
	return map[string]any{"type": "output_text", "text": text}
}

// inputImage renders an image block as an inline data URL (REQ-ATT-002).
func inputImage(block core.ContentBlock) (map[string]any, bool) {
	if len(block.Data) == 0 || block.MediaType == "" {
		return nil, false
	}
	return map[string]any{
		"type":      "input_image",
		"image_url": "data:" + block.MediaType + ";base64," + base64.StdEncoding.EncodeToString(block.Data),
	}, true
}

func toolResultImages(block core.ContentBlock) []any {
	out := make([]any, 0, len(block.Images))
	for _, image := range block.Images {
		if part, ok := inputImage(image); ok {
			out = append(out, part)
		}
	}
	return out
}

func functionCall(block core.ContentBlock) map[string]any {
	arguments := strings.TrimSpace(string(block.Input))
	if arguments == "" || arguments == "null" {
		arguments = "{}"
	}
	return map[string]any{
		"type":      "function_call",
		"call_id":   block.ID,
		"name":      block.Name,
		"arguments": arguments,
	}
}

func functionCallOutput(block core.ContentBlock) map[string]any {
	return map[string]any{
		"type":    "function_call_output",
		"call_id": block.ID,
		"output":  block.Output,
	}
}

// reasoningReplay returns the stored reasoning item of a thinking block, or
// false when the block is not a Codex reasoning block (REQ-CDX-004).
func reasoningReplay(signature string) (json.RawMessage, bool) {
	data, ok := strings.CutPrefix(signature, reasoningPrefix)
	if !ok {
		return nil, false
	}
	data = strings.TrimSpace(data)
	if data == "" || !json.Valid([]byte(data)) {
		return nil, false
	}
	return json.RawMessage(data), true
}

// codexEffort maps lana's effort to the effort of the request. An empty
// effort sends no reasoning object (the model default applies). "off" and
// "none" send the model's lowest supported level, fallback "low": the
// backend rejects effort none (REQ-CDX-004, wire facts).
func codexEffort(model, requested string) string {
	switch requested {
	case "":
		return ""
	case models.EffortOff, "none":
		return lowestEffort(model)
	default:
		return requested
	}
}
